package main

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestAIFilePagePreservesLinesAndRevision(t *testing.T) {
	page,err:=aiPageText("one\r\n二\nthree\n","rev",2,2)
	if err!=nil || page.Content!="二\nthree\n" || page.NextLine!=4 || page.TotalLines!=4 || page.Revision!="rev" {
		t.Fatalf("unexpected page: %#v, %v",page,err)
	}
	if _,err=aiPageText("x","r",0,1);err==nil{t.Fatal("invalid start accepted")}
	if _,err=aiPageText("x","r",1,201);err==nil{t.Fatal("unbounded count accepted")}
	long:=strings.Repeat("中",aiFilePageBytes)+"\nafter"
	page,err=aiPageText(long,"rev",1,200)
	if err!=nil || !page.TruncatedLine || page.NextLine!=2 || len(page.Content)>aiFilePageBytes || !utf8.ValidString(page.Content){
		t.Fatalf("long line was not bounded safely: %#v %v",page,err)
	}
	page,err=aiPageText(long,"rev",page.NextLine,200)
	if err!=nil || page.Content!="after"{t.Fatalf("next line: %#v %v",page,err)}
}

func TestAIFileEditRejectsAmbiguousMatches(t *testing.T) {
	if _,err:=aiEditText("a a","a","b",1);err==nil{t.Fatal("ambiguous match accepted")}
	if _,err:=aiEditText("a","missing","b",1);err==nil{t.Fatal("missing match accepted")}
	if _,err:=aiEditText("a","","b",1);err==nil{t.Fatal("empty search accepted")}
	got,err:=aiEditText("a a","a","b",2)
	if err!=nil || got!="b b"{t.Fatalf("replace: %q %v",got,err)}
	if _,err:=aiEditText(strings.Repeat("x",aiFileEditLimit),"x",strings.Repeat("y",65536),1);err==nil{t.Fatal("invalid match count accepted")}
	if _,err:=aiEditText(strings.Repeat("x",aiFileEditLimit-1)+"a","a","ab",1);err==nil{t.Fatal("oversize edit accepted")}
}

func TestAIFileSearchSkipsSensitivePaths(t *testing.T) {
	for _,name:=range []string{"/project/.env","/project/.env.local","/project/.ssh/id_rsa","/project/.git/config","/project/node_modules/package/index.js","/etc/shadow","/root/.aws/credentials"}{
		if aiSearchPathAllowed(name){t.Fatalf("sensitive or excluded path accepted: %s",name)}
	}
	if !aiSearchPathAllowed("/home/project/main.go"){t.Fatal("ordinary source file rejected")}
}

func TestAIFileToolsPreserveApprovalBoundaries(t *testing.T) {
	r:=newAIToolRegistry()
	for _,mode:=range []string{"auto","review"}{
		for _,name:=range []string{"sftp_read_range","sftp_edit","sftp_search_files","sftp_search_content"}{
			def,ok:=r.lookup(name)
			if !ok{t.Fatal("tool missing",name)}
			sensitive:=aiToolPolicyContext{mode:mode,args:aiToolArguments{Path:"/project/file"},canonicalPath:"/etc/shadow"}
			if !def.approval(sensitive).Required{t.Fatal("sensitive canonical path bypassed approval",name)}
			linked:=aiToolPolicyContext{mode:mode,args:aiToolArguments{Path:"/project/file"},canonicalPath:"/project/file",sftpLinked:true}
			if !def.approval(linked).Required{t.Fatal("symlink bypassed approval",name)}
		}
		search,_:=r.lookup("sftp_search_content")
		if !search.approval(aiToolPolicyContext{mode:mode,args:aiToolArguments{Path:"/project"},canonicalPath:"/project"}).Required{t.Fatal("recursive content search bypassed approval")}
		edit,_:=r.lookup("sftp_edit")
		if !edit.approval(aiToolPolicyContext{mode:mode,args:aiToolArguments{Path:"/etc/config"},canonicalPath:"/etc/config"}).Required{t.Fatal("system edit bypassed approval")}
	}
}

func TestAIMutationToolsAlwaysRequireApproval(t *testing.T) {
	r:=newAIToolRegistry()
	for _,name:=range []string{"sftp_create_file","sftp_mkdir","sftp_move","sftp_delete","sftp_chmod"}{
		def,ok:=r.lookup(name)
		if !ok||def.mutationOperation==""{t.Fatal("missing validation wiring",name)}
		for _,mode:=range []string{"auto","review"}{
			if !def.approval(aiToolPolicyContext{mode:mode,args:aiToolArguments{Path:"/project/a",Destination:"/project/b"}}).Required{t.Fatal("approval bypass",name,mode)}
			p:=def.approval(aiToolPolicyContext{mode:mode,args:aiToolArguments{Path:"/project/a",Destination:"/etc/shadow"}})
			if !p.Required||p.Policy!="sensitive"{t.Fatal("sensitive destination missed",name,mode)}
		}
	}
}
