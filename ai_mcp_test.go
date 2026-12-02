package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hctty27/openshell/internal/store"
)

func TestAIMCPConfigAndOptIn(t *testing.T){
	path:=filepath.Join(t.TempDir(),"mcp.json")
	if servers,err:=aiMCPLoadConfig(path);err!=nil||len(servers)!=0{t.Fatalf("missing config: %v %v",servers,err)}
	raw:=`{"servers":[{"id":"demo","enabled":true,"url":"https://example.com/mcp","allowedTools":["read"]}]}`
	if err:=os.WriteFile(path,[]byte(raw),0600);err!=nil{t.Fatal(err)}
	servers,err:=aiMCPLoadConfig(path)
	if err!=nil||len(servers)!=1{t.Fatalf("config: %v %v",servers,err)}
	r:=newAIToolRegistry()
	if _,ok:=r.lookup("mcp_call");ok{t.Fatal("MCP enabled by default")}
	r.addMCP(servers)
	for _,name:=range []string{"mcp_servers","mcp_list","mcp_call"}{
		d,ok:=r.lookup(name)
		if !ok||!d.externalMCP||!d.independentOnly{t.Fatal("missing MCP registration",name)}
		if name!="mcp_servers"&&!d.approval(aiToolPolicyContext{mode:"auto"}).Required{t.Fatal("approval bypass",name)}
	}
	for _,spec:=range r.specs(aiToolSpecContext{terminalMode:true}){
		if strings.HasPrefix(spec["function"].(map[string]any)["name"].(string),"mcp_"){t.Fatal("MCP advertised in terminal mode")}
	}
	for _,endpoint:=range []string{"http://example.com/mcp","https://user:pass@example.com/mcp","https://example.com/mcp?token=x","https://example.com/mcp#x","file:///tmp/mcp"}{
		if aiMCPValidateServer(aiMCPServer{ID:"demo",URL:endpoint,AllowedTools:[]string{"read"}})==nil{t.Fatal("unsafe URL accepted",endpoint)}
	}
	if err:=os.WriteFile(path,[]byte(raw+" {}"),0600);err!=nil{t.Fatal(err)}
	if _,err:=aiMCPLoadConfig(path);err==nil{t.Fatal("trailing JSON accepted")}
}

func TestAIMCPPrepareChecksAllowlistAndNormalizes(t *testing.T){
	r:=newAIToolRegistry()
	r.addMCP([]aiMCPServer{{ID:"demo",URL:"https://example.com/mcp",AllowedTools:[]string{"read"}}})
	args:=aiToolArguments{MCPServer:"demo",MCPTool:"read",MCPArguments:json.RawMessage(`{ "z": 1, "a": "text" }`)}
	summary,err:=r.prepareMCP("mcp_call",&args)
	if err!=nil||!strings.Contains(summary,string(args.MCPArguments))||string(args.MCPArguments)!=`{"a":"text","z":1}`{t.Fatalf("approval mismatch: %s %v",summary,err)}
	args.MCPTool="delete"
	if _,err=r.prepareMCP("mcp_call",&args);err==nil{t.Fatal("unlisted tool accepted")}
	args.MCPTool="read";args.MCPArguments=json.RawMessage("null")
	if _,err=r.prepareMCP("mcp_call",&args);err==nil{t.Fatal("non-object arguments accepted")}
	// Unregistered external tool calls cannot bypass normal target validation.
	a:=&App{}
	call:=store.AIToolCall{Function:store.AIFunction{Name:"mcp_call",Arguments:`{"server_id":"demo","tool_name":"delete","arguments":{}}`}}
	result:=a.executeAIToolWithRegistry(r,context.Background(),"task",call,nil,"auto",nil)
	if result.Status!="failed"||!strings.Contains(result.Output,"allowlisted"){t.Fatalf("unexpected result: %#v",result)}
}

func TestAIMCPHTTPHandshakeDiscoveryAndCall(t *testing.T){
	const token="fixture-token"
	t.Setenv("OPENSHELL_MCP_TEST_TOKEN",token)
	srv:=httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter,r *http.Request){
		if r.Header.Get("Authorization")!="Bearer "+token{t.Error("missing token");w.WriteHeader(401);return}
		if r.Method=="DELETE"{w.WriteHeader(204);return}
		var req struct{
			ID json.RawMessage `json:"id"`
			Method string `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		if json.NewDecoder(r.Body).Decode(&req)!=nil{w.WriteHeader(400);return}
		if req.Method!="initialize"&&(r.Header.Get("Mcp-Session-Id")!="session"||r.Header.Get("Mcp-Protocol-Version")!=aiMCPProtocol){
			t.Error("missing negotiated session/version");w.WriteHeader(400);return
		}
		var result any
		switch req.Method{
		case "initialize":
			w.Header().Set("Mcp-Session-Id","session")
			result=map[string]any{"protocolVersion":aiMCPProtocol,"capabilities":map[string]any{"tools":map[string]any{}}}
		case "notifications/initialized":w.WriteHeader(202);return
		case "tools/list":
			result=map[string]any{"tools":[]map[string]any{
				{"name":"read","description":"read item","inputSchema":map[string]any{"type":"object"}},
				{"name":"delete","description":"not allowed","inputSchema":map[string]any{"type":"object"}},
			}}
		case "tools/call":
			var params struct{Name string `json:"name"`;Arguments map[string]any `json:"arguments"`}
			if json.Unmarshal(req.Params,&params)!=nil||params.Name!="read"||params.Arguments["key"]!="value"{t.Error("unexpected call");w.WriteHeader(400);return}
			result=map[string]any{"content":[]map[string]any{{"type":"text","text":"hello"},{"type":"image","data":"not-forwarded"}}}
		default:w.WriteHeader(400);return
		}
		reply,_:=json.Marshal(map[string]any{"jsonrpc":"2.0","id":req.ID,"result":result})
		if req.Method=="tools/call"{
			w.Header().Set("Content-Type","text/event-stream")
			_,_=w.Write([]byte(": ping\n\ndata: "+string(reply)+"\n\n"));return
		}
		w.Header().Set("Content-Type","application/json");_,_=w.Write(reply)
	}))
	defer srv.Close()
	m,err:=aiMCPNewHTTP(aiMCPServer{ID:"demo",URL:srv.URL,TokenEnv:"OPENSHELL_MCP_TEST_TOKEN",AllowedTools:[]string{"read"}})
	if err!=nil{t.Fatal(err)}
	defer m.close()
	ctx:=context.Background()
	if err=m.initialize(ctx);err!=nil{t.Fatal(err)}
	tools,err:=m.list(ctx)
	if err!=nil||len(tools)!=1||tools[0].Name!="read"{t.Fatalf("list: %v %v",tools,err)}
	result,err:=m.call(ctx,"read",json.RawMessage(`{"key":"value"}`))
	if err!=nil||result.Status!="success"||!strings.Contains(result.Output,"hello")||strings.Contains(result.Output,"not-forwarded"){t.Fatalf("call: %#v %v",result,err)}
	if _,err=m.call(ctx,"delete",json.RawMessage("{}"));err==nil{t.Fatal("unlisted call accepted")}
}

func TestAIMCPHTTPResponseLimits(t *testing.T){
	for _,data:=range []string{strings.Repeat("x",aiMCPResponseLimit+1),`{"jsonrpc":"2.0","id":999,"result":{}}`}{
		if _,err:=aiMCPReadReply(strings.NewReader(data),"application/json",1);err==nil{t.Fatal("invalid response accepted")}
	}
	if _,err:=aiMCPReadReply(strings.NewReader("data: {\"jsonrpc\":\"2.0\",\"id\":2,\"result\":{}}\n\n"),"text/event-stream",1);err==nil{t.Fatal("unmatched SSE accepted")}
}
