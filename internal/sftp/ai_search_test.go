//go:build !windows

package sftp

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAISearchBoundedAndNoSymlinkTraversal(t *testing.T) {
	m,ref:=advancedManager(t)
	root:=t.TempDir()
	outside:=t.TempDir()
	write:=func(name,body string){t.Helper();if err:=os.WriteFile(name,[]byte(body),0600);err!=nil{t.Fatal(err)}}
	nested:=filepath.Join(root,"src")
	if err:=os.Mkdir(nested,0700);err!=nil{t.Fatal(err)}
	normal:=filepath.Join(nested,"main.go")
	write(normal,"hello\nneedle here\n")
	write(filepath.Join(root,".env"),"needle secret")
	write(filepath.Join(root,"large.txt"),strings.Repeat("needle",aiSearchFileBytes))
	write(filepath.Join(root,"binary.txt"),"needle\x00data")
	write(filepath.Join(outside,"outside.txt"),"needle outside")
	if err:=os.Symlink(outside,filepath.Join(root,"link"));err!=nil{t.Fatal(err)}
	if err:=os.Symlink(filepath.Join(outside,"outside.txt"),filepath.Join(root,"alias.txt"));err!=nil{t.Fatal(err)}
	allowed:=func(name string)bool{return filepath.Base(name)!=".env"}
	result,err:=m.AISearch(context.Background(),ref,root,"needle",true,allowed)
	if err!=nil{t.Fatal(err)}
	if len(result.Matches)!=1 || result.Matches[0].Path!=normal || result.Matches[0].Line!=2 || result.Matches[0].Preview!="needle here"{
		t.Fatalf("unexpected matches: %#v",result)
	}
	if result.Skipped<4 {t.Fatalf("expected excluded entries: %#v",result)}
	names,err:=m.AISearch(context.Background(),ref,root,"MAIN.GO",false,allowed)
	if err!=nil||len(names.Matches)!=1||names.Matches[0].Path!=normal{t.Fatalf("filename search: %#v %v",names,err)}
	if _,err=m.AISearch(context.Background(),ref,"/","needle",false,allowed);err==nil{t.Fatal("unscoped root search accepted")}
	ctx,cancel:=context.WithCancel(context.Background());cancel()
	if _,err=m.AISearch(ctx,ref,root,"needle",false,allowed);!errors.Is(err,context.Canceled){t.Fatalf("cancelled search: %v",err)}
}
