package main

import (
	"path"
	"regexp"
	"strings"
)

var aiRoutineScriptName = regexp.MustCompile(`^(build|test|lint|check|typecheck|type-check|format|compile|verify)(:[a-z0-9][a-z0-9:_-]*)?$`)

var aiRoutineMavenGoals = map[string]bool{
	"clean": true, "compile": true, "test": true, "package": true, "verify": true, "install": true,
}

var aiRoutineGradleGoals = map[string]bool{
	"clean": true, "test": true, "build": true, "check": true, "assemble": true,
	"classes": true, "compileJava": true, "compileTestJava": true,
}

var aiRoutineMakeTargets = map[string]bool{
	"test": true, "build": true, "check": true, "lint": true, "format": true, "fmt": true, "all": true,
}

// aiShellRoutineOperation allows only recognizable project workflows. It is
// intentionally narrower than arbitrary shell execution: no interpreters,
// downloaded scripts, command substitutions, file redirections, or
// unrecognized package-manager tasks are admitted. A single absolute cd
// prefix is supported for independent SSH commands and is resolved again
// against the live SFTP filesystem before execution.
func aiShellRoutineOperation(command string) bool {
	parts, ok := aiShellSplitSafeAnd(command)
	if !ok || len(parts) == 0 {
		return false
	}
	// Chaining is accepted only when it begins with one verified absolute
	// working directory. Do not turn arbitrary "cmd && cmd" sequences into
	// a general shell-chain allowlist.
	start := 0
	if len(parts) > 1 {
		stages, parsed := aiShellSimpleParse(parts[0])
		if !parsed || len(stages) != 1 || !aiShellSafeWorkingDirectory(stages[0]) {
			return false
		}
		start = 1
	}
	for _, part := range parts[start:] {
		stages, parsed := aiShellSimpleParse(part)
		if !parsed || aiShellFileAccessNeedsApproval(part) {
			return false
		}
		for _, words := range stages {
			if aiShellReadOnlyWords(words) {
				continue
			}
			if !aiShellRoutineStage(words) {
				return false
			}
		}
	}
	return true
}

// aiShellSplitSafeAnd splits only on unquoted &&. Every resulting segment is
// parsed independently by aiShellSimpleParse; all other shell control
// operators remain rejected.
func aiShellSplitSafeAnd(command string) ([]string, bool) {
	s := strings.TrimSpace(command)
	if s == "" {
		return nil, false
	}
	var parts []string
	start := 0
	var quote byte
	for i := 0; i < len(s); i++ {
		c := s[i]
		if quote != 0 {
			if c == '\\' && quote == '"' {
				return nil, false
			}
			if c == quote {
				quote = 0
			}
			continue
		}
		if strings.HasPrefix(s[i:], "2>&1") {
			i += 3
			continue
		}
		switch c {
		case '\'', '"':
			quote = c
		case '&':
			if i+1 >= len(s) || s[i+1] != '&' {
				return nil, false
			}
			part := strings.TrimSpace(s[start:i])
			if part == "" {
				return nil, false
			}
			parts = append(parts, part)
			i++
			start = i + 1
		case ';', '\n', '\r', '`', '$', '(', ')', '{', '}', '!', '\\', '<':
			return nil, false
		}
	}
	if quote != 0 {
		return nil, false
	}
	last := strings.TrimSpace(s[start:])
	if last == "" {
		return nil, false
	}
	return append(parts, last), true
}

func aiShellSafeWorkingDirectory(words []string) bool {
	if len(words) != 2 || words[0] != "cd" {
		return false
	}
	dir := path.Clean(words[1])
	if !path.IsAbs(dir) || strings.ContainsAny(dir, "*?[]{}$`") ||
		aiPathIsSensitive(dir) {
		return false
	}
	for _, part := range strings.Split(words[1], "/") {
		if part == ".." {
			return false
		}
	}
	if strings.HasPrefix(dir, "/root/") {
		sub := strings.TrimPrefix(dir, "/root/")
		return sub != "" && !strings.HasPrefix(sub, ".")
	}
	return !aiWriteIsSystem(dir)
}

// aiShellWorkingDirectory extracts the first cd target from the narrowly
// supported "cd /absolute/project && ..." form.
func aiShellWorkingDirectory(command string) (string, bool) {
	parts, ok := aiShellSplitSafeAnd(command)
	if !ok || len(parts) < 2 {
		return "", false
	}
	stages, ok := aiShellSimpleParse(parts[0])
	if !ok || len(stages) != 1 || !aiShellSafeWorkingDirectory(stages[0]) {
		return "", false
	}
	return stages[0][1], true
}

// aiShellReplaceWorkingDirectory replaces the checked alias with its canonical
// path so execution does not follow a symlink after the policy check.
func aiShellReplaceWorkingDirectory(command, canonical string) (string, bool) {
	parts, ok := aiShellSplitSafeAnd(command)
	if !ok || len(parts) < 2 || strings.ContainsAny(canonical, "'\n\r\x00") {
		return "", false
	}
	parts[0] = "cd '" + canonical + "'"
	return strings.Join(parts, " && "), true
}

func aiShellRoutineStage(words []string) bool {
	if len(words) == 0 {
		return false
	}
	executable := words[0]
	name := path.Base(executable)
	dir := ""
	if i := strings.LastIndexByte(executable, '/'); i >= 0 {
		dir = executable[:i]
		if dir == "" {
			dir = "/"
		}
	}
	if name == "gradlew" || name == "mvnw" {
		if dir != "." {
			return false
		}
	} else if !aiShellSafeCommandDirs[dir] {
		return false
	}
	if strings.ContainsAny(name, "*?[]=~") {
		return false
	}
	args := words[1:]
	switch name {
	case "go":
		return aiGoRoutineArgs(args)
	case "npm", "pnpm", "yarn", "bun":
		return aiNodeRoutineArgs(name, args)
	case "cargo":
		return aiCargoRoutineArgs(args)
	case "mvn", "mvnw":
		return !aiRoutineHasFlag(args, "-Dproject.build.directory", "-DoutputDirectory", "-Dproject.build.outputDirectory") &&
			aiRoutineGoalArgs(args, aiRoutineMavenGoals)
	case "gradle", "gradlew":
		return !aiRoutineHasFlag(args, "-Dorg.gradle.project.buildDir", "-PbuildDir") &&
			aiRoutineGoalArgs(args, aiRoutineGradleGoals)
	case "make":
		return aiRoutineGoalArgs(args, aiRoutineMakeTargets)
	case "tsc":
		return aiRoutineHasExactFlag(args, "--noEmit") && !aiRoutineHasLongRunningFlag(args)
	case "eslint":
		return !aiRoutineHasFlag(args, "--fix") && !aiRoutineHasLongRunningFlag(args)
	case "prettier":
		return !aiRoutineHasFlag(args, "--write", "-w") && !aiRoutineHasLongRunningFlag(args)
	case "ruff":
		return len(args) > 0 && args[0] == "check" &&
			!aiRoutineHasFlag(args, "--fix") && !aiRoutineHasLongRunningFlag(args)
	case "pytest", "vitest", "jest", "playwright", "mypy", "phpunit", "ctest":
		return len(args) == 0 || !aiRoutineHasLongRunningFlag(args)
	case "docker", "podman":
		if len(args) > 0 && args[0] == "build" {
			return !aiRoutineHasLongRunningFlag(args) && !aiRoutineHasFlag(args, "--output", "-o")
		}
		if len(args) > 1 && args[0] == "compose" {
			switch args[1] {
			case "build":
				return !aiRoutineHasLongRunningFlag(args)
			case "logs":
				return !aiRoutineHasLongRunningFlag(args) && !aiRoutineHasFollowFlag(args)
			case "ps", "images", "top", "ls", "port":
				return !aiRoutineHasLongRunningFlag(args)
			}
		}
		return false
	default:
		return false
	}
}

func aiGoRoutineArgs(args []string) bool {
	if len(args) == 0 || aiRoutineHasFlag(args, "-exec", "-toolexec", "-o") {
		return false
	}
	switch args[0] {
	case "build", "test", "vet", "fmt":
		return !aiRoutineHasLongRunningFlag(args)
	case "get":
		return !aiRoutineHasExternalSource(args[1:])
	case "mod":
		return len(args) > 1 && (args[1] == "tidy" || args[1] == "download") &&
			!aiRoutineHasExternalSource(args[2:])
	default:
		return false
	}
}

func aiNodeRoutineArgs(manager string, args []string) bool {
	if len(args) == 0 || aiRoutineHasGlobalInstallFlag(args) {
		return false
	}
	sub := args[0]
	switch sub {
	case "install", "ci", "add", "i":
		return !aiRoutineHasExternalSource(args[1:])
	case "test", "build", "lint", "check", "typecheck":
		return true
	case "run":
		return len(args) > 1 && aiRoutineScriptName.MatchString(args[1]) &&
			!aiRoutineHasLongRunningFlag(args[2:])
	default:
		return (manager == "yarn" || manager == "pnpm" || manager == "bun") &&
			aiRoutineScriptName.MatchString(sub) && !aiRoutineHasLongRunningFlag(args[1:])
	}
}

func aiCargoRoutineArgs(args []string) bool {
	if len(args) == 0 || aiRoutineHasFlag(args, "--config", "--manifest-path", "--target-dir", "--out-dir") {
		return false
	}
	switch args[0] {
	case "build", "test", "check", "fmt", "clippy":
		return !aiRoutineHasLongRunningFlag(args)
	case "add":
		return !aiRoutineHasExternalSource(args[1:])
	default:
		return false
	}
}

func aiRoutineGoalArgs(args []string, allowed map[string]bool) bool {
	found := false
	for _, arg := range args {
		if strings.HasPrefix(arg, "-") {
			if arg == "-f" || arg == "--file" || arg == "--makefile" ||
				arg == "-b" || arg == "--build-file" || strings.HasPrefix(arg, "--build-file=") ||
				arg == "--directory" || strings.HasPrefix(arg, "--directory=") ||
				arg == "-p" || arg == "-C" || arg == "--project-dir" ||
				arg == "-I" || arg == "--init-script" || strings.HasPrefix(arg, "--init-script=") ||
				arg == "-c" || arg == "--settings-file" || strings.HasPrefix(arg, "--settings-file=") ||
				arg == "--include-build" || strings.HasPrefix(arg, "--include-build=") ||
				arg == "-s" || arg == "--settings" || arg == "-gs" || arg == "--global-settings" ||
				arg == "--eval" || strings.HasPrefix(arg, "--eval=") ||
				strings.HasPrefix(arg, "-f=") || strings.HasPrefix(arg, "-p=") ||
				strings.HasPrefix(arg, "-C=") || strings.HasPrefix(arg, "-I=") ||
				strings.HasPrefix(arg, "-c=") || strings.HasPrefix(arg, "-s=") ||
				strings.HasPrefix(arg, "-gs=") || strings.HasPrefix(arg, "--file=") ||
				strings.HasPrefix(arg, "--makefile=") || strings.HasPrefix(arg, "--project-dir=") ||
				strings.HasPrefix(arg, "--settings=") || strings.HasPrefix(arg, "--global-settings=") {
				return false
			}
			continue
		}
		if !allowed[arg] {
			return false
		}
		found = true
	}
	return found
}

func aiRoutineHasExactFlag(args []string, flag string) bool {
	for i, arg := range args {
		if arg == flag && (i+1 >= len(args) || strings.ToLower(args[i+1]) != "false") {
			return true
		}
	}
	return false
}

func aiRoutineHasFlag(args []string, flags ...string) bool {
	for _, arg := range args {
		for _, flag := range flags {
			if arg == flag || strings.HasPrefix(arg, flag+"=") {
				return true
			}
		}
	}
	return false
}

func aiRoutineHasGlobalInstallFlag(args []string) bool {
	for _, arg := range args {
		if arg == "-g" || arg == "--global" || strings.HasPrefix(arg, "--global=") ||
			arg == "--prefix" || strings.HasPrefix(arg, "--prefix=") ||
			arg == "--registry" || strings.HasPrefix(arg, "--registry=") ||
			arg == "--script-shell" || strings.HasPrefix(arg, "--script-shell=") {
			return true
		}
	}
	return false
}

func aiRoutineHasExternalSource(args []string) bool {
	for _, arg := range args {
		lower := strings.ToLower(arg)
		if strings.Contains(lower, "://") || strings.HasPrefix(lower, "git+") ||
			strings.HasPrefix(lower, "github:") || strings.HasPrefix(lower, "git@") {
			return true
		}
	}
	return false
}

func aiRoutineHasFollowFlag(args []string) bool {
	for _, arg := range args {
		if arg == "-f" || arg == "--follow" {
			return true
		}
	}
	return false
}

func aiRoutineHasLongRunningFlag(args []string) bool {
	for _, arg := range args {
		switch strings.ToLower(arg) {
		case "--watch", "--watchall", "--watch-all", "--serve", "--open", "--dev", "--daemon":
			return true
		}
	}
	return false
}
