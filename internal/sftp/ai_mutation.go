package sftp

import (
	"context"
	"errors"
	"io"
	"os"
	"path"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/hctty27/openshell/internal/domain"
	pkg "github.com/pkg/sftp"
)

type AIMutation struct {
	Operation string
	Path string
	Destination string
	Content string
	Mode string
}

// Only direct, canonical paths are accepted. In particular, a destination
// that does not exist must have an existing, verified parent directory.
func aiMutationPath(name string) error {
	if err:=protectRoot("remote",name);err!=nil{return err}
	if len(name)>4096 || path.Clean(name)!=name || strings.ContainsAny(name,"\x00\r\n"){return errors.New("provide a direct absolute non-root path")}
	return nil
}

func aiDirectExisting(c *pkg.Client,name string)(os.FileInfo,error){
	if err:=validate("remote",name);err!=nil{return nil,err}
	if path.Clean(name)!=name{return nil,errors.New("non-canonical path")}
	current:=""
	var info os.FileInfo
	var err error
	if name=="/"{return c.Lstat(name)}
	parts:=strings.Split(strings.TrimPrefix(name,"/"),"/")
	for i,part:=range parts{
		current+="/"+part
		info,err=c.Lstat(current)
		if err!=nil{return nil,err}
		if info.Mode()&os.ModeSymlink!=0{return nil,errors.New("symbolic links are not allowed for AI file operations")}
		if i<len(parts)-1&&!info.IsDir(){return nil,errors.New("parent is not a directory")}
	}
	canonical,err:=c.RealPath(name)
	if err!=nil{return nil,err}
	if canonical!=name{return nil,errors.New("remote path is not canonical")}
	return info,nil
}

func aiDirectNew(c *pkg.Client,name string)error{
	if err:=aiMutationPath(name);err!=nil{return err}
	parent,err:=aiDirectExisting(c,path.Dir(name))
	if err!=nil{return err}
	if !parent.IsDir(){return errors.New("destination parent is not a directory")}
	return checkNotExists(c.Lstat,name)
}

func aiMutationMode(value string)(os.FileMode,error){
	if len(value)!=3&&len(value)!=4{return 0,errors.New("permissions must be 3 or 4 octal digits")}
	for _,r:=range value{if r<'0'||r>'7'{return 0,errors.New("invalid octal permission")}}
	n,err:=strconv.ParseUint(value,8,16)
	if err!=nil||n>0777{return 0,errors.New("special permission bits are not allowed")}
	return os.FileMode(n),nil
}

func aiValidateMutation(c *pkg.Client,req AIMutation)(os.FileInfo,error){
	if err:=aiMutationPath(req.Path);err!=nil{return nil,err}
	switch req.Operation{
	case "create":
		if len(req.Content)>65536||!utf8.ValidString(req.Content)||strings.ContainsRune(req.Content,0){return nil,errors.New("new file content must be UTF-8, at most 64 KiB")}
		return nil,aiDirectNew(c,req.Path)
	case "mkdir":
		return nil,aiDirectNew(c,req.Path)
	case "move","delete","chmod":
		info,err:=aiDirectExisting(c,req.Path)
		if err!=nil{return nil,err}
		if !info.IsDir()&&!info.Mode().IsRegular(){return nil,errors.New("only regular files and directories are supported")}
		if req.Operation=="move"{
			if req.Destination==req.Path||strings.HasPrefix(req.Destination,req.Path+"/"){return nil,errors.New("cannot move a path onto itself or into its descendants")}
			if err=aiDirectNew(c,req.Destination);err!=nil{return nil,err}
		}
		if req.Operation=="chmod"{if _,err=aiMutationMode(req.Mode);err!=nil{return nil,err}}
		return info,nil
	default:return nil,errors.New("unsupported AI file operation")
	}
}

// Validate before showing approval, then validate again on the actual operation
// channel. SFTP cannot make all pathname checks atomic against unrelated writers.
func(m *Manager) AIValidateMutation(ctx context.Context,ref domain.ConnectionRef,req AIMutation)error{
	if err:=ctx.Err();err!=nil{return err}
	c,release,err:=m.borrowRemote(ref)
	if err!=nil{return err}
	defer release()
	_,err=aiValidateMutation(c,req)
	if err!=nil{return err}
	return ctx.Err()
}

// AIMutationUnconfirmedError means a mutating request may already have
// reached the remote filesystem. The caller must inspect rather than replay.
type AIMutationUnconfirmedError struct{ Err error }
func(e *AIMutationUnconfirmedError) Error()string{return e.Err.Error()}
func(e *AIMutationUnconfirmedError) Unwrap()error{return e.Err}

func aiMutationOutcome(err error)error{
	if err==nil{return nil}
	return &AIMutationUnconfirmedError{Err:err}
}

func(m *Manager) AIMutate(ctx context.Context,ref domain.ConnectionRef,req AIMutation)error{
	if err:=ctx.Err();err!=nil{return err}
	c,err:=m.remote(ref)
	if err!=nil{return err}
	defer c.Close()
	stop:=context.AfterFunc(ctx,func(){_ = c.Close()})
	defer stop()
	info,err:=aiValidateMutation(c,req)
	if err!=nil{return err}
	if err=ctx.Err();err!=nil{return err}
	switch req.Operation{
	case "create":
		// Exclusive open never overwrites an existing file. If a write fails,
		// report a possibly partial file; do not blindly delete by pathname.
		f,e:=c.OpenFile(req.Path,os.O_WRONLY|os.O_CREATE|os.O_EXCL)
		if e!=nil{return aiMutationOutcome(e)}
		// Set restrictive mode before sending content.
		if e=f.Chmod(0600);e!=nil{_ = f.Close();return aiMutationOutcome(errors.New("file may have been created; could not set permissions: "+e.Error()))}
		_,e=io.WriteString(f,req.Content)
		closeErr:=f.Close()
		if e!=nil{return aiMutationOutcome(errors.New("file may have been partially created: "+e.Error()))}
		if closeErr!=nil{return aiMutationOutcome(errors.New("file creation could not be confirmed: "+closeErr.Error()))}
		return nil
	case "mkdir":return aiMutationOutcome(c.Mkdir(req.Path))
	case "move":
		// Standard SFTP Rename rejects an existing destination on compliant
		// servers. Do not use PosixRename, which intentionally overwrites.
		return aiMutationOutcome(c.Rename(req.Path,req.Destination))
	case "delete":
		if info.IsDir(){return aiMutationOutcome(c.RemoveDirectory(req.Path))}
		return aiMutationOutcome(c.Remove(req.Path))
	case "chmod":
		mode,_:=aiMutationMode(req.Mode)
		return aiMutationOutcome(c.Chmod(req.Path,mode))
	}
	return errors.New("unsupported AI file operation")
}
