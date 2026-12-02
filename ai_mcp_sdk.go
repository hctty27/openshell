package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Keep authorization and discovery policy in OpenShell. Only the protocol
// transport/session is delegated to the official SDK.
type aiMCPConnection interface {
	initialize(context.Context) error
	list(context.Context) ([]aiMCPToolInfo,error)
	call(context.Context,string,json.RawMessage)(aiToolResult,error)
	close()
}

type aiMCPSDK struct {
	server aiMCPServer
	session *mcp.ClientSession
	httpClient *http.Client
}

type aiMCPLimitedBody struct {
	io.ReadCloser
	remaining int64
}
func(b *aiMCPLimitedBody) Read(p []byte)(int,error){
	if b.remaining==0{
		var one [1]byte
		n,err:=b.ReadCloser.Read(one[:])
		if n>0{return 0,errors.New("MCP HTTP response exceeds 256 KiB")}
		return 0,err
	}
	if int64(len(p))>b.remaining{p=p[:int(b.remaining)]}
	n,err:=b.ReadCloser.Read(p);b.remaining-=int64(n);return n,err
}

type aiMCPSDKHTTPTransport struct{
	base http.RoundTripper
	token string
}
func(t *aiMCPSDKHTTPTransport) RoundTrip(req *http.Request)(*http.Response,error){
	req=req.Clone(req.Context())
	if t.token!=""{req.Header.Set("Authorization","Bearer "+t.token)}
	resp,err:=t.base.RoundTrip(req)
	if err!=nil{return nil,err}
	if resp.ContentLength>aiMCPResponseLimit{_ = resp.Body.Close();return nil,errors.New("MCP HTTP response exceeds 256 KiB")}
	resp.Body=&aiMCPLimitedBody{ReadCloser:resp.Body,remaining:aiMCPResponseLimit}
	return resp,nil
}
func(t *aiMCPSDKHTTPTransport) CloseIdleConnections(){
	if c,ok:=t.base.(interface{CloseIdleConnections()});ok{c.CloseIdleConnections()}
}

func (s *aiMCPSDK) initialize(ctx context.Context)error{
	if err:=aiMCPValidateServer(s.server);err!=nil{return err}
	var transport mcp.Transport
	if s.server.Transport=="stdio"{
		if runtime.GOOS=="windows"&&!strings.EqualFold(filepath.Ext(s.server.Command),".exe"){return errors.New("Windows stdio requires an executable .exe")}
		info,err:=os.Stat(s.server.Command)
		if err!=nil||!info.Mode().IsRegular(){return errors.New("configured MCP executable unavailable")}
		cmd:=exec.CommandContext(ctx,s.server.Command,s.server.Args...)
		cmd.Dir=filepath.Dir(s.server.Command)
		cmd.Env=aiMCPStdioEnv(s.server)
		cmd.Stderr=io.Discard
		cmd.WaitDelay=2*time.Second
		transport=&mcp.CommandTransport{Command:cmd,TerminateDuration:500*time.Millisecond,MaxLineLength:aiMCPResponseLimit}
	}else{
		legacy,err:=aiMCPNewHTTP(s.server)
		if err!=nil{return err}
		s.httpClient=legacy.client
		s.httpClient.Transport=&aiMCPSDKHTTPTransport{base:s.httpClient.Transport,token:legacy.token}
		transport=&mcp.StreamableClientTransport{Endpoint:s.server.URL,HTTPClient:s.httpClient,DisableStandaloneSSE:true,MaxRetries:-1,MaxEventSize:aiMCPResponseLimit}
	}
	// Explicit empty capabilities prevent the SDK's historical default roots
	// capability. No sampling, elicitation or filesystem roots are exposed.
	client:=mcp.NewClient(&mcp.Implementation{Name:"OpenShell",Version:"1.0"},&mcp.ClientOptions{Capabilities:&mcp.ClientCapabilities{}})
	// Default to legacy negotiation for existing servers. New stateless
	// protocol is opt-in until its metadata/header behavior is validated.
	version:=s.server.ProtocolVersion
	if version==""{version=aiMCPProtocol}
	session,err:=client.Connect(ctx,transport,&mcp.ClientSessionOptions{ProtocolVersion:version})
	if err!=nil{return errors.New("MCP SDK connection or initialization failed")}
	s.session=session
	return nil
}
func(s *aiMCPSDK) close(){
	if s.session!=nil{_ = s.session.Close()}
	if s.httpClient!=nil{s.httpClient.CloseIdleConnections()}
}
func(s *aiMCPSDK) list(ctx context.Context)([]aiMCPToolInfo,error){
	if s.session==nil{return nil,errors.New("MCP not connected")}
	out:=[]aiMCPToolInfo{}
	seen:=map[string]bool{}
	cursor:=""
	for i:=0;i<4;i++{
		result,err:=s.session.ListTools(ctx,&mcp.ListToolsParams{Cursor:cursor})
		if err!=nil||result==nil{return nil,errors.New("MCP SDK tool discovery failed")}
		raw,err:=json.Marshal(result)
		if err!=nil||len(raw)>aiMCPResponseLimit{return nil,errors.New("MCP tool list exceeds limits")}
		for _,tool:=range result.Tools{
			if tool==nil||!s.server.permits(tool.Name)||seen[tool.Name]||len(tool.Description)>2048{continue}
			schema,err:=json.Marshal(tool.InputSchema)
			if err!=nil||len(schema)>8192{continue}
			var object map[string]any
			if json.Unmarshal(schema,&object)!=nil||object["type"]!="object"{continue}
			seen[tool.Name]=true
			out=append(out,aiMCPToolInfo{Name:tool.Name,Description:tool.Description,InputSchema:schema})
		}
		cursor=result.NextCursor
		if cursor==""{return out,nil}
		if len(cursor)>4096{return nil,errors.New("invalid MCP pagination cursor")}
	}
	return nil,errors.New("MCP tool discovery exceeded 4 pages")
}
func(s *aiMCPSDK) call(ctx context.Context,name string,args json.RawMessage)(aiToolResult,error){
	if s.session==nil||!s.server.permits(name){return aiToolResult{},errors.New("MCP tool unavailable or not allowlisted")}
	normalized,err:=aiMCPArguments(args)
	if err!=nil{return aiToolResult{},err}
	result,err:=s.session.CallTool(ctx,&mcp.CallToolParams{Name:name,Arguments:normalized})
	if err!=nil||result==nil{return aiToolResult{},errors.New("MCP SDK tool call failed")}
	if result.NeedsInput(){return aiToolResult{Status:"unknown",Output:"External MCP requested additional input; OpenShell will not automatically submit it or retry."},nil}
	raw,err:=json.Marshal(result)
	if err!=nil||len(raw)>aiMCPResponseLimit{return aiToolResult{},errors.New("MCP result exceeds limits")}
	var out strings.Builder
	for _,content:=range result.Content{
		if t,ok:=content.(*mcp.TextContent);ok&&t!=nil{out.WriteString(t.Text);out.WriteByte('\n')}
	}
	if result.StructuredContent!=nil{
		b,err:=json.Marshal(result.StructuredContent);if err!=nil{return aiToolResult{},errors.New("invalid MCP structured result")};out.Write(b)
	}
	if out.Len()==0{out.WriteString("[No text result; non-text MCP content is not forwarded.]")}
	status:="success";if result.IsError{status="failed"}
	return aiToolResult{Status:status,Output:truncateAIOutput(out.String(),32768)},nil
}
