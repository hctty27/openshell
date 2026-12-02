package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"os"
	"strings"
	"time"
)

const aiMCPProtocol = "2025-11-25"
const aiMCPResponseLimit = 256 * 1024
const aiMCPArgumentLimit = 16 * 1024

type aiMCPHTTP struct {
	stdio *aiMCPStdio
	server aiMCPServer
	client *http.Client
	token string
	session string
	version string
	nextID int
}
type aiMCPReply struct {
	JSONRPC string `json:"jsonrpc"`
	ID json.RawMessage `json:"id"`
	Result json.RawMessage `json:"result"`
	Error *struct{Code int `json:"code"`} `json:"error"`
}

func aiMCPNewHTTP(s aiMCPServer)(*aiMCPHTTP,error){
	if err:=aiMCPValidateServer(s);err!=nil{return nil,err}
	if s.Transport=="stdio"{return nil,errors.New("not an HTTP MCP server")}
	token:=""
	if s.TokenEnv!=""{
		token=os.Getenv(s.TokenEnv)
		if token==""||len(token)>8192||strings.ContainsAny(token,"\r\n"){return nil,errors.New("configured MCP token is unavailable or invalid")}
	}
	transport:=http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy=nil
	transport.ResponseHeaderTimeout=20*time.Second
	client:=&http.Client{Transport:transport,Timeout:40*time.Second,CheckRedirect:func(*http.Request,[]*http.Request)error{return http.ErrUseLastResponse}}
	return &aiMCPHTTP{server:s,client:client,token:token,version:aiMCPProtocol},nil
}
func (m *aiMCPHTTP) request(ctx context.Context,verb string,body []byte)(*http.Response,error){
	req,err:=http.NewRequestWithContext(ctx,verb,m.server.URL,bytes.NewReader(body))
	if err!=nil{return nil,errors.New("cannot create MCP request")}
	req.Header.Set("Accept","application/json, text/event-stream")
	req.Header.Set("MCP-Protocol-Version",m.version)
	if verb=="POST"{req.Header.Set("Content-Type","application/json")}
	if m.session!=""{req.Header.Set("Mcp-Session-Id",m.session)}
	if m.token!=""{req.Header.Set("Authorization","Bearer "+m.token)}
	resp,err:=m.client.Do(req)
	if err!=nil{return nil,errors.New("MCP transport failed or timed out")}
	return resp,nil
}
func aiMCPDecodeReply(data []byte,id int)(json.RawMessage,bool,error){
	var reply aiMCPReply
	if err:=json.Unmarshal(data,&reply);err!=nil||reply.JSONRPC!="2.0"{return nil,false,errors.New("invalid MCP JSON-RPC response")}
	if string(reply.ID)!=fmt.Sprint(id){return nil,false,nil}
	if reply.Error!=nil{return nil,true,fmt.Errorf("MCP RPC error %d",reply.Error.Code)}
	if len(reply.Result)==0{return nil,true,errors.New("MCP response omitted result")}
	return reply.Result,true,nil
}
func aiMCPReadReply(r io.Reader,media string,id int)(json.RawMessage,error){
	limited:=&io.LimitedReader{R:r,N:aiMCPResponseLimit+1}
	if media=="application/json"{
		data,err:=io.ReadAll(limited)
		if err!=nil{return nil,errors.New("MCP response read failed")}
		if len(data)>aiMCPResponseLimit{return nil,errors.New("MCP response exceeds 256 KiB")}
		result,matched,err:=aiMCPDecodeReply(data,id)
		if err!=nil{return nil,err}
		if !matched{return nil,errors.New("MCP response ID mismatch")}
		return result,nil
	}
	if media!="text/event-stream"{return nil,errors.New("unsupported MCP response media type")}
	scanner:=bufio.NewScanner(limited)
	scanner.Buffer(make([]byte,4096),aiMCPResponseLimit)
	var data []string
	for scanner.Scan(){
		line:=strings.TrimSuffix(scanner.Text(),"\r")
		if line==""{
			if len(data)==0{continue}
			result,matched,err:=aiMCPDecodeReply([]byte(strings.Join(data,"\n")),id)
			data=nil
			if err!=nil{return nil,err}
			if matched{return result,nil}
		}else if strings.HasPrefix(line,"data:"){
			data=append(data,strings.TrimPrefix(strings.TrimPrefix(line,"data:")," "))
		}
	}
	return nil,errors.New("MCP stream ended without matching response or exceeded limits")
}
func(m *aiMCPHTTP) rpc(ctx context.Context,method string,params any,notify bool)(json.RawMessage,error){
	msg:=map[string]any{"jsonrpc":"2.0","method":method,"params":params}
	id:=0
	if !notify{m.nextID++;id=m.nextID;msg["id"]=id}
	body,err:=json.Marshal(msg)
	if err!=nil{return nil,errors.New("cannot encode MCP request")}
	if m.stdio!=nil{return m.stdio.exchange(ctx,body,id,notify)}
	resp,err:=m.request(ctx,"POST",body)
	if err!=nil{return nil,err}
	defer resp.Body.Close()
	if resp.StatusCode<200||resp.StatusCode>=300{return nil,fmt.Errorf("MCP HTTP status %d",resp.StatusCode)}
	if method=="initialize"{
		session:=resp.Header.Get("Mcp-Session-Id")
		if len(session)>256{return nil,errors.New("invalid MCP session ID")}
		for _,r:=range session{if r<0x21||r>0x7e{return nil,errors.New("invalid MCP session ID")}}
		m.session=session
	}
	if notify{
		if resp.StatusCode!=http.StatusAccepted&&resp.StatusCode!=http.StatusNoContent{return nil,errors.New("MCP notification was not accepted")}
		return nil,nil
	}
	media,_,err:=mime.ParseMediaType(resp.Header.Get("Content-Type"))
	if err!=nil{return nil,errors.New("invalid MCP content type")}
	return aiMCPReadReply(resp.Body,media,id)
}
func(m *aiMCPHTTP) initialize(ctx context.Context)error{
	raw,err:=m.rpc(ctx,"initialize",map[string]any{"protocolVersion":aiMCPProtocol,"capabilities":map[string]any{},"clientInfo":map[string]any{"name":"OpenShell","version":"1.0"}},false)
	if err!=nil{return err}
	var result struct{Version string `json:"protocolVersion"`;Capabilities map[string]json.RawMessage `json:"capabilities"`}
	if err=json.Unmarshal(raw,&result);err!=nil{return errors.New("invalid MCP initialization")}
	if result.Version!=aiMCPProtocol&&result.Version!="2025-06-18"{return errors.New("unsupported MCP protocol version")}
	if _,ok:=result.Capabilities["tools"];!ok{return errors.New("MCP server does not advertise tools")}
	m.version=result.Version
	_,err=m.rpc(ctx,"notifications/initialized",map[string]any{},true)
	return err
}
func(m *aiMCPHTTP) close(){
	if m.stdio!=nil{m.stdio.close();return}
	defer m.client.CloseIdleConnections()
	if m.session==""{return}
	ctx,cancel:=context.WithTimeout(context.Background(),2*time.Second);defer cancel()
	resp,err:=m.request(ctx,"DELETE",nil)
	if err==nil{_ = resp.Body.Close()}
}

type aiMCPToolInfo struct {
	Name string `json:"name"`
	Description string `json:"description,omitempty"`
	InputSchema json.RawMessage `json:"inputSchema"`
}
func(m *aiMCPHTTP) list(ctx context.Context)([]aiMCPToolInfo,error){
	out:=[]aiMCPToolInfo{}
	cursor:=""
	seen:=map[string]bool{}
	for i:=0;i<4;i++{
		params:=map[string]any{}
		if cursor!=""{params["cursor"]=cursor}
		raw,err:=m.rpc(ctx,"tools/list",params,false)
		if err!=nil{return nil,err}
		var result struct{Tools []aiMCPToolInfo `json:"tools"`;NextCursor string `json:"nextCursor"`}
		if err=json.Unmarshal(raw,&result);err!=nil{return nil,errors.New("invalid MCP tool list")}
		for _,tool:=range result.Tools{
			if !m.server.permits(tool.Name)||seen[tool.Name]{continue}
			if len(tool.InputSchema)>8192||len(tool.Description)>2048{continue}
			var schema map[string]any
			if json.Unmarshal(tool.InputSchema,&schema)!=nil||schema["type"]!="object"{continue}
			seen[tool.Name]=true
			out=append(out,tool)
		}
		cursor=result.NextCursor
		if cursor==""{return out,nil}
		if len(cursor)>4096{return nil,errors.New("invalid MCP pagination cursor")}
	}
	return nil,errors.New("MCP tool discovery exceeded 4 pages")
}
func(m *aiMCPHTTP) call(ctx context.Context,name string,args json.RawMessage)(aiToolResult,error){
	if !m.server.permits(name){return aiToolResult{},errors.New("MCP tool is not allowlisted")}
	raw,err:=m.rpc(ctx,"tools/call",map[string]any{"name":name,"arguments":args},false)
	if err!=nil{return aiToolResult{},err}
	var result struct {
		IsError bool `json:"isError"`
		Content []struct{Type string `json:"type"`; Text string `json:"text"`} `json:"content"`
		Structured json.RawMessage `json:"structuredContent"`
	}
	if json.Unmarshal(raw,&result)!=nil{return aiToolResult{},errors.New("invalid MCP tool result")}
	var output strings.Builder
	for _,c:=range result.Content{
		if c.Type=="text"{output.WriteString(c.Text);output.WriteByte('\n')}
	}
	if len(result.Structured)>0&&string(result.Structured)!="null"{output.WriteString(string(result.Structured))}
	if output.Len()==0{output.WriteString("[No text result; non-text MCP content is not forwarded.]")}
	status:="success";if result.IsError{status="failed"}
	return aiToolResult{Output:truncateAIOutput(output.String(),32768),Status:status},nil
}
