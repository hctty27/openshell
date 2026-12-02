package main

import (
	"bufio"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestAIMCPStdioFixture(t *testing.T){
	if os.Getenv("OPENSHELL_MCP_STDIO_FIXTURE")!="1"{return}
	scanner:=bufio.NewScanner(os.Stdin)
	enc:=json.NewEncoder(os.Stdout)
	for scanner.Scan(){
		var req struct{ID json.RawMessage `json:"id"`;Method string `json:"method"`}
		if json.Unmarshal(scanner.Bytes(),&req)!=nil{os.Exit(2)}
		var result any
		switch req.Method{
		case "initialize":result=map[string]any{"protocolVersion":aiMCPProtocol,"capabilities":map[string]any{"tools":map[string]any{}}}
		case "notifications/initialized":continue
		case "tools/list":result=map[string]any{"tools":[]any{map[string]any{"name":"read","inputSchema":map[string]any{"type":"object"}},map[string]any{"name":"hidden","inputSchema":map[string]any{"type":"object"}}}}
		case "tools/call":result=map[string]any{"content":[]any{map[string]any{"type":"text","text":"stdio-ok"}}}
		default:os.Exit(3)
		}
		if enc.Encode(map[string]any{"jsonrpc":"2.0","id":req.ID,"result":result})!=nil{os.Exit(4)}
	}
	os.Exit(0)
}

func TestAIMCPStdioHandshakeAndAllowlist(t *testing.T){
	t.Setenv("OPENSHELL_MCP_STDIO_FIXTURE","1")
	t.Setenv("OPENSHELL_MCP_UNRELATED_SECRET","private")
	exe,err:=os.Executable()
	if err!=nil{t.Fatal(err)}
	s:=aiMCPServer{ID:"local",Transport:"stdio",Command:exe,Args:[]string{"-test.run=^TestAIMCPStdioFixture$"},Env:[]string{"OPENSHELL_MCP_STDIO_FIXTURE"},AllowedTools:[]string{"read"}}
	for _,item:=range aiMCPStdioEnv(s){if strings.HasPrefix(item,"OPENSHELL_MCP_UNRELATED_SECRET="){t.Fatal("unconfigured environment secret inherited")}}
	ctx,cancel:=context.WithTimeout(context.Background(),10*time.Second);defer cancel()
	m,err:=aiMCPConnect(ctx,s)
	if err!=nil{t.Fatal(err)}
	defer m.close()
	if err=m.initialize(ctx);err!=nil{t.Fatal(err)}
	items,err:=m.list(ctx)
	if err!=nil||len(items)!=1||items[0].Name!="read"{t.Fatalf("discovery: %v %v",items,err)}
	result,err:=m.call(ctx,"read",json.RawMessage("{}"))
	if err!=nil||result.Status!="success"||!strings.Contains(result.Output,"stdio-ok"){t.Fatalf("call: %v %v",result,err)}
	if _,err=m.call(ctx,"hidden",json.RawMessage("{}"));err==nil{t.Fatal("unlisted tool accepted")}
	r:=newAIToolRegistry()
	r.addMCP([]aiMCPServer{s})
	args:=aiToolArguments{MCPServer:s.ID,MCPTool:"read",MCPArguments:json.RawMessage("{}")}
	summary,err:=r.prepareMCP("mcp_call",&args)
	if err!=nil||!strings.Contains(summary,exe)||!strings.Contains(summary,"-test.run="){t.Fatalf("incomplete approval: %s %v",summary,err)}
}

func TestAIMCPConfigSavePreservesDisabledAndRejectsInvalid(t *testing.T){
	name:=filepath.Join(t.TempDir(),"mcp.json")
	items:=[]aiMCPServer{{ID:"one",URL:"https://example.com/mcp",AllowedTools:[]string{"lookup"}},{ID:"two",Enabled:true,URL:"https://example.com/mcp",AllowedTools:[]string{"read"}}}
	if err:=aiMCPSaveConfig(name,items);err!=nil{t.Fatal(err)}
	saved,err:=aiMCPReadConfig(name)
	if err!=nil||len(saved)!=2||saved[0].Enabled{t.Fatalf("read config: %v %v",saved,err)}
	enabled,err:=aiMCPLoadConfig(name)
	if err!=nil||len(enabled)!=1||enabled[0].ID!="two"{t.Fatalf("enabled: %v %v",enabled,err)}
	if err=aiMCPSaveConfig(name,[]aiMCPServer{items[0],items[0]});err==nil{t.Fatal("duplicate IDs accepted")}
	if err=aiMCPSaveConfig(name,[]aiMCPServer{{ID:"bad",Transport:"stdio",Command:"relative",AllowedTools:[]string{"read"}}});err==nil{t.Fatal("relative executable accepted")}
	if err=aiMCPSaveConfig(name,items[:1]);err!=nil{t.Fatal(err)}
	enabled,err=aiMCPLoadConfig(name)
	if err!=nil||len(enabled)!=0{t.Fatalf("disabled config: %v %v",enabled,err)}
}
