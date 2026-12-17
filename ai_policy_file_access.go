package main

import (
	"path"
	"regexp"
	"strings"
	"unicode/utf8"
)

var aiShellContentReaders = map[string]bool{
	"cat":true,"head":true,"tail":true,"wc":true,"grep":true,"egrep":true,"fgrep":true,
	"sort":true,"cut":true,"column":true,"nl":true,"uniq":true,"diff":true,"cmp":true,
	"comm":true,"strings":true,"sha256sum":true,"sha1sum":true,"sha512sum":true,"md5sum":true,"cksum":true,
}

var aiStdinCount = regexp.MustCompile(`^(-[0-9]+|-n[0-9]+|-c[0-9]+|--lines=[0-9]+|--bytes=[0-9]+)$`)
var aiGrepStdinFlags = regexp.MustCompile(`^-[ivEFncwxoqs]+$`)
var aiGrepStdinNumFlag = regexp.MustCompile(`^-[ABCm][0-9]+$`)
var aiWCStdinFlags = regexp.MustCompile(`^-[lwcLm]+$`)
var aiSortStdinFlags = regexp.MustCompile(`^-[bdfghinRrMuvz]+$`)
var aiSortKeySpec = regexp.MustCompile(`^[0-9]+(,[0-9]+)?([bdfghinRrM])?$`)
var aiUniqStdinFlags = regexp.MustCompile(`^-[cdiu]+$`)
var aiCutRangeSpec = regexp.MustCompile(`^[0-9,-]+$`)

// Shell syntax alone cannot prove the file actually opened by the remote
// process. Rather than guessing the cwd, following symlinks in a separate
// channel, or racing a realpath check against open(), require approval for
// file-content readers. Ordinary text files can use the SFTP path policy.
// Keep common inspection pipelines that consume only stdin quiet.
func aiShellFileAccessNeedsApproval(command string) bool {
	stages,ok:=aiShellSimpleParse(command)
	if !ok{return true}
	for i,words:=range stages {
		name:=path.Base(words[0])
		args:=words[1:]
		if aiShellContentReaders[name] {
			if i==0 || !aiShellStdinFilter(name,args) {return true}
		}
		switch name {
		case "file":
			// -f and --files-from open a list file; -m reads a magic file.
			if aiAnyShortFlags(args,"fm") || aiHasLongFlag(args,"--files-from","--magic-file"){return true}
		case "date":
			if aiAnyShortFlags(args,"f")||aiHasLongFlag(args,"--file"){return true}
		case "find":
			for _,a:=range args{if strings.HasPrefix(a,"-files0-from"){return true}}
		case "journalctl":
			if aiAnyShortFlags(args,"D")||aiHasLongFlag(args,"--file","--directory","--root","--image"){return true}
		case "git":
			if aiHasLongFlag(args,"--no-index"){return true}
		}
	}
	return false
}

func aiShellStdinFilter(name string,args []string) bool {
	switch name {
	case "cat":
		return len(args)==0
	case "wc":
		for _,a:=range args {
			if !aiWCStdinFlags.MatchString(a) { return false }
		}
		return true
	case "sort":
		for i:=0; i<len(args); i++ {
			a:=args[i]
			switch {
			case aiSortStdinFlags.MatchString(a):
			case a=="-k":
				if i+1>=len(args) || !aiSortKeySpec.MatchString(args[i+1]) { return false }
				i++
			case strings.HasPrefix(a,"-k") && len(a)>2:
				if !aiSortKeySpec.MatchString(a[2:]) { return false }
			case a=="-t":
				if i+1>=len(args) || utf8.RuneCountInString(args[i+1])!=1 { return false }
				i++
			case strings.HasPrefix(a,"-t") && len(a)>2:
				if utf8.RuneCountInString(a[2:])!=1 { return false }
			default:
				return false
			}
		}
		return true
	case "uniq":
		for _,a:=range args {
			if !aiUniqStdinFlags.MatchString(a) { return false }
		}
		return true
	case "cut":
		for i:=0; i<len(args); i++ {
			a:=args[i]
			switch {
			case a=="-s":
			case a=="-d":
				if i+1>=len(args) || utf8.RuneCountInString(args[i+1])!=1 { return false }
				i++
			case strings.HasPrefix(a,"-d") && len(a)>2:
				if utf8.RuneCountInString(a[2:])!=1 { return false }
			case a=="-f" || a=="-c" || a=="-b":
				if i+1>=len(args) || !aiCutRangeSpec.MatchString(args[i+1]) { return false }
				i++
			case (strings.HasPrefix(a,"-f") || strings.HasPrefix(a,"-c") || strings.HasPrefix(a,"-b")) && len(a)>2:
				if !aiCutRangeSpec.MatchString(a[2:]) { return false }
			default:
				return false
			}
		}
		return true
	case "head","tail":
		if len(args)==0{return true}
		if len(args)==1{return aiStdinCount.MatchString(args[0])}
		if len(args)==2&&(args[0]=="-n"||args[0]=="-c"){
			return regexp.MustCompile(`^[0-9]+$`).MatchString(args[1])
		}
	case "grep","egrep","fgrep":
		if len(args)==0{return false}
		pattern := ""
		for i:=0; i<len(args); i++ {
			a:=args[i]
			switch {
			case aiGrepStdinFlags.MatchString(a), aiGrepStdinNumFlag.MatchString(a):
			case a=="-A" || a=="-B" || a=="-C" || a=="-m":
				if i+1>=len(args) || !regexp.MustCompile(`^[0-9]+$`).MatchString(args[i+1]) { return false }
				i++
			case strings.HasPrefix(a,"-"):
				return false
			default:
				if pattern != "" || i != len(args)-1 { return false }
				pattern = a
			}
		}
		// Quoted and unquoted shell words are normalized by the parser;
		// expansion characters must not turn the pattern into file args.
		return pattern!=""&&!strings.HasPrefix(pattern,"-")&&!strings.ContainsAny(pattern,"*?[]~{}$"+string(rune(96)))
	}
	return false
}
