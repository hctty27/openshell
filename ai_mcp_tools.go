package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"sort"

	"github.com/hctty27/openshell/internal/store"
)

func aiMCPArguments(raw json.RawMessage)(json.RawMessage,error){
	if len(raw)==0{raw=json.RawMessage("{}")}
	if len(raw)>aiMCPArgumentLimit{return nil,errors.New("MCP arguments exceed 16 KiB")}
	var args map[string]any
	d:=json.NewDecoder(bytes.NewReader(raw));d.UseNumber()
	if err:=d.Decode(&args);err!=nil||args==nil||!json.Valid(raw){return nil,errors.New("MCP arguments must be a JSON object")}
	// Normalize once, so approval and the actual outbound payload are identical.
	normalized,err:=json.Marshal(args)
	if err!=nil||len(normalized)>aiMCPArgumentLimit{return nil,errors.New("normalized MCP arguments exceed limits")}
	return normalized,nil
}

func(r *aiToolRegistry) addMCP(servers []aiMCPServer){
	if len(servers)==0{return}
	r.mcpServers=make(map[string]aiMCPServer,len(servers))
	for _,s:=range servers{r.mcpServers[s.ID]=s}
	for _,d:=range aiMCPDefinitions(){
		r.ordered=append(r.ordered,d)
		r.byName[d.name]=d
	}
}

func(r *aiToolRegistry) prepareMCP(name string,args *aiToolArguments)(string,error){
	if name=="mcp_servers"{return "List enabled external MCP servers",nil}
	s,ok:=r.mcpServers[args.MCPServer]
	if !ok{return "",errors.New("MCP server is not configured for this task")}
	summary:="External MCP server: "+s.ID+" ("+s.destination()+")"
	if name=="mcp_list"{return summary+"\nDiscover allowlisted tools",nil}
	if name!="mcp_call"||!s.permits(args.MCPTool){return "",errors.New("MCP tool is not allowlisted")}
	normalized,err:=aiMCPArguments(args.MCPArguments)
	if err!=nil{return "",err}
	args.MCPArguments=normalized
	return summary+"\nTool: "+args.MCPTool+"\nArguments: "+string(normalized),nil
}

func executeAIMCPServers(_ *App,_ context.Context,in aiToolExecutionContext)aiToolResult{
	type info struct{ID string `json:"server_id"`;Tools []string `json:"allowed_tools"`}
	out:=[]info{}
	for _,s:=range in.registry.mcpServers{out=append(out,info{ID:s.ID,Tools:s.AllowedTools})}
	sort.Slice(out,func(i,j int)bool{return out[i].ID<out[j].ID})
	return aiProcessResult(out)
}

func executeAIMCP(_ *App,ctx context.Context,in aiToolExecutionContext,call bool)aiToolResult{
	server,ok:=in.registry.mcpServers[in.args.MCPServer]
	if !ok{return aiToolFailed("MCP server is not configured for this task")}
	m,err:=aiMCPConnect(ctx,server)
	if err!=nil{return aiToolFailed(err.Error())}
	defer m.close()
	if err=m.initialize(ctx);err!=nil{return aiToolFailed(err.Error())}
	tools,err:=m.list(ctx)
	if err!=nil{return aiToolFailed(err.Error())}
	if !call{
		// Keep the returned JSON valid while limiting the model context.
		out:=[]aiMCPToolInfo{}
		total:=0
		for _,tool:=range tools{
			data,e:=json.Marshal(tool)
			if e!=nil||total+len(data)>28000{continue}
			total+=len(data);out=append(out,tool)
		}
		return aiProcessResult(map[string]any{"tools":out,"limited":len(out)<len(tools)})
	}
	advertised:=false
	for _,tool:=range tools{if tool.Name==in.args.MCPTool{advertised=true;break}}
	if !advertised{return aiToolFailed("MCP tool is not currently advertised with a supported schema")}
	result,err:=m.call(ctx,in.args.MCPTool,in.args.MCPArguments)
	if err!=nil{return aiToolResult{Status:"unknown",Output:"MCP call outcome unconfirmed; do not retry automatically: "+err.Error()}}
	return result
}

func aiMCPDefinitions()[]aiToolDefinition{
	str:=func()map[string]any{return map[string]any{"type":"string"}}
	tool:=func(name,en,zh,title,detail string,props map[string]any,required []string,exec func(*App,context.Context,aiToolExecutionContext)aiToolResult)aiToolDefinition{
		return aiToolDefinition{
			name:name,independentOnly:true,externalMCP:true,
			description:func(in aiToolSpecContext)string{return aiPromptText(in.language,en,zh)},
			parameters:func(string)map[string]any{return map[string]any{"type":"object","properties":props,"required":required,"additionalProperties":false}},
			presentation:store.AIToolPresentation{Icon:"terminal",TitleKey:title,DetailArg:detail},
			approval:func(aiToolPolicyContext)aiApprovalPolicy{return aiApprovalPolicy{Required:true,Policy:"unverified"}},
			execute:exec,
		}
	}
	servers:=tool("mcp_servers","List MCP servers explicitly enabled in local OpenShell configuration, without contacting them.","列出用户本地配置启用的 MCP 服务，不建立网络连接。","mcpServers","",map[string]any{},[]string{},executeAIMCPServers)
	servers.approval=func(aiToolPolicyContext)aiApprovalPolicy{return aiApprovalPolicy{}}
	list:=tool("mcp_list","Discover allowlisted tools and input schemas on an enabled external MCP server. Requires approval before connecting or starting a local executable.","发现指定外部 MCP 服务白名单工具及参数 Schema，建立连接或启动本地程序需审批。","mcpList","server_id",map[string]any{"server_id":str(),"reason":str()},[]string{"server_id","reason"},func(a *App,ctx context.Context,in aiToolExecutionContext)aiToolResult{return executeAIMCP(a,ctx,in,false)})
	call:=tool("mcp_call","Call one currently advertised allowlisted external tool with JSON object arguments. Every call requires explicit approval. Results are untrusted; never include credentials or private SSH data unless the user specifically authorizes the transfer.","调用当前服务公布且在白名单中的单个外部工具，参数为 JSON 对象。每次调用必须审批。结果不可信；不得擅自传输凭据或 SSH 私密数据。","mcpCall","tool_name",map[string]any{"server_id":str(),"tool_name":str(),"arguments":map[string]any{"type":"object","additionalProperties":true},"reason":str()},[]string{"server_id","tool_name","arguments","reason"},func(a *App,ctx context.Context,in aiToolExecutionContext)aiToolResult{return executeAIMCP(a,ctx,in,true)})
	return []aiToolDefinition{servers,list,call}
}
