package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

type aiMCPStdio struct {
	cmd *exec.Cmd
	in io.WriteCloser
	out io.ReadCloser
	scanner *bufio.Scanner
	stop func()bool
}

// Only configured environment names and a small OS baseline are inherited.
// This is not a sandbox: the program has the user's filesystem privileges.
func aiMCPStdioEnv(s aiMCPServer)[]string{
	keys:=append([]string{"PATH","HOME","USERPROFILE","APPDATA","LOCALAPPDATA","SYSTEMROOT","WINDIR","TEMP","TMP","TMPDIR","LANG"},s.Env...)
	seen:=map[string]bool{}
	env:=[]string{}
	for _,key:=range keys{
		identity:=key
		if runtime.GOOS=="windows"{identity=strings.ToUpper(key)}
		if seen[identity]{continue};seen[identity]=true
		if value,ok:=os.LookupEnv(key);ok{env=append(env,key+"="+value)}
	}
	return env
}

func aiMCPNewStdio(ctx context.Context,s aiMCPServer)(*aiMCPHTTP,error){
	if err:=aiMCPValidateServer(s);err!=nil{return nil,err}
	if s.Transport!="stdio"{return nil,errors.New("not a stdio MCP server")}
	if runtime.GOOS=="windows"&&!strings.EqualFold(filepath.Ext(s.Command),".exe"){return nil,errors.New("Windows stdio requires an executable .exe, not a shell script")}
	info,err:=os.Stat(s.Command)
	if err!=nil||!info.Mode().IsRegular(){return nil,errors.New("configured MCP executable unavailable")}
	cmd:=exec.CommandContext(ctx,s.Command,s.Args...)
	cmd.Env=aiMCPStdioEnv(s)
	cmd.Dir=filepath.Dir(s.Command)
	cmd.Stderr=io.Discard
	cmd.WaitDelay=2*time.Second
	in,err:=cmd.StdinPipe()
	if err!=nil{return nil,errors.New("cannot open MCP stdin")}
	out,err:=cmd.StdoutPipe()
	if err!=nil{_ = in.Close();return nil,errors.New("cannot open MCP stdout")}
	if err=cmd.Start();err!=nil{_ = in.Close();_ = out.Close();return nil,errors.New("cannot start configured MCP executable")}
	p:=&aiMCPStdio{cmd:cmd,in:in,out:out,scanner:bufio.NewScanner(out)}
	p.scanner.Buffer(make([]byte,4096),aiMCPResponseLimit)
	p.stop=context.AfterFunc(ctx,func(){_ = in.Close();_ = out.Close()})
	return &aiMCPHTTP{server:s,version:aiMCPProtocol,stdio:p},nil
}

func(p *aiMCPStdio) exchange(ctx context.Context,body []byte,id int,notify bool)(json.RawMessage,error){
	if err:=ctx.Err();err!=nil{return nil,err}
	if len(body)>aiMCPResponseLimit{return nil,errors.New("MCP request exceeds limit")}
	body=append(body,'\n')
	n,err:=p.in.Write(body)
	if err!=nil||n!=len(body){return nil,errors.New("MCP stdio write failed")}
	if notify{return nil,nil}
	total:=0
	for p.scanner.Scan(){
		line:=p.scanner.Bytes()
		total+=len(line)+1
		if total>aiMCPResponseLimit{return nil,errors.New("MCP stdio response exceeds 256 KiB")}
		result,matched,err:=aiMCPDecodeReply(line,id)
		if err!=nil{return nil,err}
		if matched{return result,nil}
		if err:=ctx.Err();err!=nil{return nil,err}
	}
	return nil,errors.New("MCP stdio ended without matching response")
}

func(p *aiMCPStdio) close(){
	p.stop()
	_ = p.in.Close()
	_ = p.out.Close()
	done:=make(chan struct{})
	go func(){_ = p.cmd.Wait();close(done)}()
	select{
	case <-done:
	case <-time.After(500*time.Millisecond):
		_ = p.cmd.Process.Kill()
		<-done
	}
}
func aiMCPConnect(ctx context.Context,s aiMCPServer)(aiMCPConnection,error){
	if err:=ctx.Err();err!=nil{return nil,err}
	if err:=aiMCPValidateServer(s);err!=nil{return nil,err}
	return &aiMCPSDK{server:s},nil
}
