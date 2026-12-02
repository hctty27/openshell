package main

import (
	"context"
	"errors"
	"time"
)

// These methods are desktop UI bindings only, not model-callable tools.
func(a *App) AIMCPServers()([]aiMCPServer,error){
	items,err:=aiMCPReadConfig(a.aiMCPConfigPath)
	if items==nil{items=[]aiMCPServer{}}
	return items,err
}
func(a *App) AISaveMCPServers(items []aiMCPServer)error{
	a.aiMu.Lock()
	defer a.aiMu.Unlock()
	if len(a.aiTasks)>0{return errors.New("stop active AI tasks before changing MCP configuration")}
	if items==nil{items=[]aiMCPServer{}}
	return aiMCPSaveConfig(a.aiMCPConfigPath,items)
}
type aiMCPTestResult struct{
	Tools []string `json:"tools"`
	LatencyMS int64 `json:"latencyMs"`
}
func(a *App) AITestMCPServer(server aiMCPServer)(aiMCPTestResult,error){
	if err:=aiMCPValidateServer(server);err!=nil{return aiMCPTestResult{},err}
	ctx:=a.ctx
	if ctx==nil{ctx=context.Background()}
	ctx,cancel:=context.WithTimeout(ctx,30*time.Second);defer cancel()
	start:=time.Now()
	m,err:=aiMCPConnect(ctx,server)
	if err!=nil{return aiMCPTestResult{},err}
	defer m.close()
	if err=m.initialize(ctx);err!=nil{return aiMCPTestResult{},err}
	items,err:=m.list(ctx)
	if err!=nil{return aiMCPTestResult{},err}
	result:=aiMCPTestResult{Tools:[]string{},LatencyMS:time.Since(start).Milliseconds()}
	for _,item:=range items{result.Tools=append(result.Tools,item.Name)}
	return result,nil
}
