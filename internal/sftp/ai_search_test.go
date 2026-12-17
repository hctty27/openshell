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

func TestSFTPContextCancellationAndLargeSearchRead(t *testing.T) {
	m, ref := advancedManager(t)
	root := t.TempDir()
	largePath := filepath.Join(root, "big.log")
	content := strings.Repeat("alpha beta gamma\n", 4000) + "needle_over_32k\n"
	if err := os.WriteFile(largePath, []byte(content), 0600); err != nil { t.Fatal(err) }

	doc, err := m.ReadRemoteText(ref, largePath)
	if err != nil { t.Fatal(err) }

	res, err := m.AISearch(context.Background(), ref, root, "needle_over_32k", true, func(string) bool { return true })
	if err != nil || len(res.Matches) != 1 || res.Matches[0].Path != largePath {
		t.Fatalf("expected >32 KiB search match, got %#v err=%v", res, err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := m.ListContext(ctx, ref, "remote", root); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected canceled ListContext, got %v", err)
	}
	if _, _, err := m.AIResolveRemotePathContext(ctx, ref, largePath); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected canceled AIResolveRemotePathContext, got %v", err)
	}
	if _, err := m.SaveRemoteTextContext(ctx, ref, largePath, doc.Revision, content+"x"); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected canceled SaveRemoteTextContext, got %v", err)
	}
}
