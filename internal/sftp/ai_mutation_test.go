//go:build !windows

package sftp

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestAIMutationNonOverwritingAndScoped(t *testing.T) {
	m,ref:=advancedManager(t)
	ctx:=context.Background()
	root:=t.TempDir()
	dir:=filepath.Join(root,"sub")
	file:=filepath.Join(dir,"file.txt")
	existing:=filepath.Join(root,"existing.txt")
	moved:=filepath.Join(root,"moved.txt")
	run:=func(req AIMutation)error{return m.AIMutate(ctx,ref,req)}
	if err:=run(AIMutation{Operation:"mkdir",Path:dir});err!=nil{t.Fatal(err)}
	if err:=run(AIMutation{Operation:"create",Path:file,Content:"hello"});err!=nil{t.Fatal(err)}
	if err:=run(AIMutation{Operation:"create",Path:file,Content:"overwrite"});err==nil{t.Fatal("existing file overwritten")}else{
		var uncertain *AIMutationUnconfirmedError
		if errors.As(err,&uncertain){t.Fatalf("known preflight rejection mislabeled: %v",err)}
	}
	raw,err:=os.ReadFile(file)
	if err!=nil||string(raw)!="hello"{t.Fatalf("content: %q %v",raw,err)}
	info,err:=os.Stat(file)
	if err!=nil||info.Mode().Perm()!=0600{t.Fatalf("initial permissions: %v %v",info,err)}
	if err:=os.WriteFile(existing,[]byte("preserve"),0600);err!=nil{t.Fatal(err)}
	if err:=run(AIMutation{Operation:"move",Path:file,Destination:existing});err==nil{t.Fatal("existing destination overwritten")}
	if err:=run(AIMutation{Operation:"delete",Path:dir});err==nil{t.Fatal("nonempty directory recursively deleted")}else{
		var uncertain *AIMutationUnconfirmedError
		if !errors.As(err,&uncertain){t.Fatalf("mutating request error must remain unconfirmed: %v",err)}
	}
	if err:=run(AIMutation{Operation:"move",Path:file,Destination:moved});err!=nil{t.Fatal(err)}
	if err:=run(AIMutation{Operation:"chmod",Path:moved,Mode:"0640"});err!=nil{t.Fatal(err)}
	info,err=os.Stat(moved)
	if err!=nil||info.Mode().Perm()!=0640{t.Fatalf("chmod: %v %v",info,err)}
	if err:=run(AIMutation{Operation:"chmod",Path:moved,Mode:"4755"});err==nil{t.Fatal("special permission bits allowed")}
	if err:=run(AIMutation{Operation:"delete",Path:moved});err!=nil{t.Fatal(err)}
	if err:=run(AIMutation{Operation:"delete",Path:dir});err!=nil{t.Fatal(err)}
	if _,err:=os.Stat(moved);!errors.Is(err,os.ErrNotExist){t.Fatalf("file not removed: %v",err)}
	raw,err=os.ReadFile(existing)
	if err!=nil||string(raw)!="preserve"{t.Fatalf("unrelated file changed: %q %v",raw,err)}
}

func TestAIMutationRejectsLinksTraversalAndChangedDestination(t *testing.T) {
	m,ref:=advancedManager(t)
	ctx:=context.Background()
	root,outside:=t.TempDir(),t.TempDir()
	link:=filepath.Join(root,"link")
	if err:=os.Symlink(outside,link);err!=nil{t.Fatal(err)}
	for _,req:=range []AIMutation{
		{Operation:"create",Path:filepath.Join(link,"file"),Content:"bad"},
		{Operation:"delete",Path:link},
		{Operation:"delete",Path:"/"},
		{Operation:"mkdir",Path:root+"/../escape"},
	}{
		if err:=m.AIMutate(ctx,ref,req);err==nil{t.Fatalf("unsafe mutation accepted: %#v",req)}
	}
	src:=filepath.Join(root,"source")
	dst:=filepath.Join(root,"destination")
	if err:=os.WriteFile(src,[]byte("source"),0600);err!=nil{t.Fatal(err)}
	req:=AIMutation{Operation:"move",Path:src,Destination:dst}
	if err:=m.AIValidateMutation(ctx,ref,req);err!=nil{t.Fatal(err)}
	if err:=os.WriteFile(dst,[]byte("new destination"),0600);err!=nil{t.Fatal(err)}
	if err:=m.AIMutate(ctx,ref,req);err==nil{t.Fatal("changed destination accepted after validation")}
	raw,err:=os.ReadFile(dst)
	if err!=nil||string(raw)!="new destination"{t.Fatalf("destination changed: %q %v",raw,err)}
	cancelled,cancel:=context.WithCancel(ctx);cancel()
	if err:=m.AIMutate(cancelled,ref,AIMutation{Operation:"delete",Path:src});!errors.Is(err,context.Canceled){t.Fatalf("cancelled mutation: %v",err)}
}
