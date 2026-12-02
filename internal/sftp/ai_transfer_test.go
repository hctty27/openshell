//go:build !windows

package sftp

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestAIReadChunkLargeFileAndUTF8(t *testing.T){
	m,ref:=advancedManager(t)
	name:=filepath.Join(t.TempDir(),"large.log")
	body:=strings.Repeat("日志内容\n",160000)+"tail-marker\n"
	if err:=os.WriteFile(name,[]byte(body),0600);err!=nil{t.Fatal(err)}
	ctx:=context.Background()
	page,err:=m.AIReadChunk(ctx,ref,name,0,16384,false,nil,nil)
	if err!=nil||page.Size<=1024*1024||page.EOF||!utf8.ValidString(page.Content)||!strings.HasPrefix(body,page.Content){t.Fatalf("chunk metadata: %#v %v",page,err)}
	next,err:=m.AIReadChunk(ctx,ref,name,page.NextOffset,16384,false,&page.Size,&page.Modified)
	if err!=nil||!strings.HasPrefix(body[page.NextOffset:],next.Content){t.Fatalf("next page: %v",err)}
	tail,err:=m.AIReadChunk(ctx,ref,name,0,100,true,nil,nil)
	if err!=nil||!tail.EOF||!strings.HasSuffix(tail.Content,"tail-marker\n")||!utf8.ValidString(tail.Content){t.Fatalf("tail: %#v %v",tail,err)}
	if _,err=m.AIReadChunk(ctx,ref,name,0,16385,false,nil,nil);err==nil{t.Fatal("oversized chunk allowed")}
	badSize:=page.Size+1
	if _,err=m.AIReadChunk(ctx,ref,name,0,20,false,&badSize,nil);err==nil{t.Fatal("changed size accepted")}
	empty:=filepath.Join(filepath.Dir(name),"empty")
	if err:=os.WriteFile(empty,nil,0600);err!=nil{t.Fatal(err)}
	zero,err:=m.AIReadChunk(ctx,ref,empty,0,16,false,nil,nil)
	if err!=nil||!zero.EOF||zero.Content!=""{t.Fatalf("empty: %#v %v",zero,err)}
}

func TestAIFileTransferRoundTripAndNoOverwrite(t *testing.T){
	m,ref:=advancedManager(t)
	local,remote:=t.TempDir(),t.TempDir()
	src:=filepath.Join(local,"source.bin")
	dst:=filepath.Join(remote,"remote.bin")
	out:=filepath.Join(local,"download.bin")
	body:=bytes.Repeat([]byte{0,1,2,255},300000)
	if err:=os.WriteFile(src,body,0600);err!=nil{t.Fatal(err)}
	start:=func(direction,source,destination string)Task{
		t.Helper();task,err:=m.StartAIFileTransfer(ref,direction,source,destination)
		if err!=nil{t.Fatal(err)}
		return awaitTransfer(t,m,task)
	}
	uploaded:=start("upload",src,dst)
	if uploaded.Status!="completed"||uploaded.Bytes!=int64(len(body)){t.Fatalf("upload: %#v",uploaded)}
	downloaded:=start("download",dst,out)
	if downloaded.Status!="completed"||downloaded.Bytes!=int64(len(body)){t.Fatalf("download: %#v",downloaded)}
	data,err:=os.ReadFile(out)
	if err!=nil||!bytes.Equal(body,data){t.Fatal("download bytes differ",err)}
	if task:=start("upload",src,dst);task.Status!="failed"{t.Fatal("upload overwrote destination",task)}
	if task:=start("download",dst,out);task.Status!="failed"{t.Fatal("download overwrote destination",task)}
	if task:=start("upload",local,filepath.Join(remote,"folder"));task.Status!="failed"{t.Fatal("recursive upload allowed",task)}
	if task:=start("download",remote,filepath.Join(local,"folder"));task.Status!="failed"{t.Fatal("recursive download allowed",task)}
	link:=filepath.Join(local,"alias")
	if err:=os.Symlink(src,link);err!=nil{t.Fatal(err)}
	if task:=start("upload",link,filepath.Join(remote,"link"));task.Status!="failed"{t.Fatal("local symlink accepted",task)}
	for _,name:=range []string{"/a/CON.txt","/a/a:b","/a/a\\b","/a/name.","/a/name ","/"}{
		if _,err:=AIDownloadName(name);err==nil{t.Fatalf("unsafe basename accepted: %s",name)}
	}
}
