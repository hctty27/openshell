package sftp

import (
	"context"
	"errors"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/hctty27/openshell/internal/domain"
	pkg "github.com/pkg/sftp"
)

// StartAIFileTransfer uses the ordinary transfer queue and UI, but with a
// narrower single-file, non-overwriting worker. Local paths must come from a
// native user picker; never accept a model-supplied local path.
func(m *Manager) StartAIFileTransfer(ref domain.ConnectionRef,direction,source,destination string)(Task,error){
	tasks,err:=m.startBatch(ref,[]TransferRequest{{Direction:direction,Source:source,Destination:destination}},true)
	if err!=nil{return Task{},err}
	return tasks[0],nil
}

// A server basename must be a single valid local path component, including on
// Windows. Reject ADS, device names, separator tricks and trailing dots/spaces.
func AIDownloadName(remote string)(string,error){
	name:=path.Base(remote)
	if name=="."||name==".."||name=="/"||!filepath.IsLocal(name)||strings.ContainsAny(name,"/\\:<>|\"?*\x00\r\n")||strings.TrimRight(name,". ")!=name{
		return "",errors.New("remote name is not safe as a local file name")
	}
	stem:=strings.ToUpper(strings.SplitN(name,".",2)[0])
	switch stem{
	case "CON","PRN","AUX","NUL","COM1","COM2","COM3","COM4","COM5","COM6","COM7","COM8","COM9","LPT1","LPT2","LPT3","LPT4","LPT5","LPT6","LPT7","LPT8","LPT9":
		return "",errors.New("remote name is reserved on Windows")
	}
	return name,nil
}

func aiLocalParent(name string)error{
	if !filepath.IsAbs(name)||filepath.Clean(name)!=name{return errors.New("local path must be absolute and normalized")}
	parent:=filepath.Dir(name)
	resolved,err:=filepath.EvalSymlinks(parent)
	if err!=nil{return err}
	if resolved!=parent{return errors.New("linked local parent is not permitted")}
	info,err:=os.Stat(parent)
	if err!=nil{return err}
	if !info.IsDir(){return errors.New("local parent is not a directory")}
	return nil
}

func aiLocalSource(name string)(os.FileInfo,error){
	if err:=aiLocalParent(name);err!=nil{return nil,err}
	info,err:=os.Lstat(name)
	if err!=nil{return nil,err}
	if !info.Mode().IsRegular(){return nil,errors.New("local source must be a regular file")}
	return info,nil
}

func (m *Manager) aiTransfer(j *job,c *pkg.Client) error {
	ctx:=j.ctx
	src,dst:=j.task.Source,j.task.Destination
	if j.task.Direction=="upload"{
		info,err:=aiLocalSource(src)
		if err!=nil{return err}
		if err=aiDirectNew(c,dst);err!=nil{return err}
		in,err:=os.Open(src)
		if err!=nil{return err}
		defer in.Close()
		actual,err:=in.Stat()
		if err!=nil{return err}
		if !os.SameFile(info,actual)||!actual.Mode().IsRegular(){return errors.New("local source changed")}
		m.update(j,func(t *Task){t.Total=info.Size()})
		temp:=dst+".openshell-ai-"+domain.NewID()+".part"
		out,err:=c.OpenFile(temp,os.O_CREATE|os.O_EXCL|os.O_WRONLY)
		if err!=nil{return err}
		// Unique temporary name, never reuse a pre-existing partial file.
		defer c.Remove(temp)
		if err=out.Chmod(0600);err!=nil{_ = out.Close();return err}
		err=copyContext(ctx,out,io.LimitReader(in,info.Size()),func(n int){m.progress(j,int64(n))})
		closeErr:=out.Close()
		if err!=nil{return err}
		if closeErr!=nil{return closeErr}
		after,err:=in.Stat()
		if err!=nil{return err}
		if after.Size()!=info.Size()||!after.ModTime().Equal(info.ModTime()){return errors.New("local source changed during upload")}
		uploaded,err:=c.Lstat(temp)
		if err!=nil{return err}
		if !uploaded.Mode().IsRegular()||uploaded.Size()!=info.Size(){return io.ErrShortWrite}
		if err=aiDirectNew(c,dst);err!=nil{return err}
		if err=ctx.Err();err!=nil{return err}
		return c.Rename(temp,dst)
	}

	info,err:=aiDirectExisting(c,src)
	if err!=nil{return err}
	if !info.Mode().IsRegular(){return errors.New("remote source must be a regular file")}
	if err=aiLocalParent(dst);err!=nil{return err}
	if err=checkNotExists(os.Lstat,dst);err!=nil{return err}
	in,err:=c.Open(src)
	if err!=nil{return err}
	defer in.Close()
	actual,err:=in.Stat()
	if err!=nil{return err}
	if !actual.Mode().IsRegular()||actual.Size()!=info.Size()||!actual.ModTime().Equal(info.ModTime()){return errors.New("remote source changed")}
	m.update(j,func(t *Task){t.Total=info.Size()})
	out,err:=os.CreateTemp(filepath.Dir(dst),".openshell-ai-*.part")
	if err!=nil{return err}
	temp:=out.Name()
	defer os.Remove(temp)
	err=copyContext(ctx,out,io.LimitReader(in,info.Size()),func(n int){m.progress(j,int64(n))})
	closeErr:=out.Close()
	if err!=nil{return err}
	if closeErr!=nil{return closeErr}
	after,err:=in.Stat()
	if err!=nil{return err}
	if after.Size()!=info.Size()||!after.ModTime().Equal(info.ModTime()){return errors.New("remote source changed during download")}
	downloaded,err:=os.Lstat(temp)
	if err!=nil{return err}
	if !downloaded.Mode().IsRegular()||downloaded.Size()!=info.Size(){return io.ErrUnexpectedEOF}
	if err=aiLocalParent(dst);err!=nil{return err}
	if err=ctx.Err();err!=nil{return err}
	// Unlike os.Rename, hard-link publication cannot replace a destination
	// created concurrently. Unsupported filesystems fail closed.
	return os.Link(temp,dst)
}
