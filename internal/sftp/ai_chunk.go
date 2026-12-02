package sftp

import (
	"context"
	"errors"
	"io"
	"os"
	"strings"
	"unicode/utf8"

	"github.com/hctty27/openshell/internal/domain"
)

const aiChunkLimit = 16 * 1024

type AIFileChunk struct {
	Offset int64 `json:"offset"`
	NextOffset int64 `json:"next_offset"`
	Size int64 `json:"size"`
	Modified int64 `json:"modified_unix"`
	EOF bool `json:"eof"`
	Content string `json:"content"`
}

// Read a bounded byte range directly from a remote regular file. Size and
// mtime are change indicators, not a cryptographic revision or a snapshot.
func (m *Manager) AIReadChunk(ctx context.Context,ref domain.ConnectionRef,name string,offset int64,length int,tail bool,expectedSize,expectedModified *int64)(AIFileChunk,error){
	var result AIFileChunk
	if offset<0||length<1||length>aiChunkLimit{return result,errors.New("offset must be nonnegative and length must be 1-16384")}
	if tail&&offset!=0{return result,errors.New("tail requires offset=0")}
	if err:=ctx.Err();err!=nil{return result,err}
	c,err:=m.remote(ref)
	if err!=nil{return result,err}
	defer c.Close()
	stop:=context.AfterFunc(ctx,func(){_ = c.Close()})
	defer stop()
	info,err:=aiDirectExisting(c,name)
	if err!=nil{return result,err}
	if !info.Mode().IsRegular(){return result,errors.New("only regular files can be read")}
	size,modified:=info.Size(),info.ModTime().Unix()
	if (expectedSize!=nil&&*expectedSize!=size)||(expectedModified!=nil&&*expectedModified!=modified){return result,errors.New("file metadata changed; restart reading")}
	if tail{offset=max(0,size-int64(length))}
	if offset>size{return result,errors.New("offset exceeds file size")}
	f,err:=c.Open(name)
	if err!=nil{return result,err}
	defer f.Close()
	// Include up to three extra bytes so the next offset does not split UTF-8.
	nbytes:=int(min(int64(length)+3,size-offset))
	buf:=make([]byte,nbytes)
	n,err:=f.ReadAt(buf,offset)
	if err!=nil&&err!=io.EOF{return result,err}
	if n!=nbytes{return result,io.ErrUnexpectedEOF}
	buf=buf[:n]
	if tail {
		for len(buf)>0&&buf[0]&0xc0==0x80{buf=buf[1:];offset++}
	}
	end:=min(len(buf),length)
	for end>0&&end<len(buf)&&!utf8.RuneStart(buf[end]){end--}
	// A very small requested page may not fit a complete rune. Consume it
	// instead (at most 4 bytes) so pagination can always make progress.
	if end==0&&len(buf)>0{
		_,end=utf8.DecodeRune(buf)
	}
	buf=buf[:end]
	if !utf8.Valid(buf)||strings.IndexByte(string(buf),0)>=0{return result,errors.New("range is not UTF-8 text; use an aligned offset or download the file")}
	after,err:=f.Stat()
	if err!=nil{return result,err}
	if after.Size()!=size||!after.ModTime().Equal(info.ModTime()){return result,errors.New("file changed during reading")}
	if err=ctx.Err();err!=nil{return result,err}
	next:=offset+int64(len(buf))
	return AIFileChunk{Offset:offset,NextOffset:next,Size:size,Modified:modified,EOF:next==size,Content:string(buf)},nil
}
