package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestAIMCPSDKHTTPProtocolsAndAllowlist(t *testing.T){
	for _,version:=range []string{"2025-06-18","2025-11-25","2026-07-28"}{
		t.Run(version,func(t *testing.T){
			var calls atomic.Int32
			server:=mcp.NewServer(&mcp.Implementation{Name:"fixture",Version:"1"},nil)
			for _,name:=range []string{"lookup","hidden"}{
				server.AddTool(&mcp.Tool{Name:name,InputSchema:map[string]any{"type":"object"}},func(_ context.Context,_ *mcp.CallToolRequest)(*mcp.CallToolResult,error){
					calls.Add(1)
					return &mcp.CallToolResult{Content:[]mcp.Content{&mcp.TextContent{Text:"fixture-ok"}}},nil
				})
			}
			handler:=mcp.NewStreamableHTTPHandler(func(*http.Request)*mcp.Server{return server},&mcp.StreamableHTTPOptions{Stateless:version=="2026-07-28",JSONResponse:true})
			srv:=httptest.NewServer(handler);defer srv.Close()
			ctx,cancel:=context.WithTimeout(context.Background(),10*time.Second);defer cancel()
			conn,err:=aiMCPConnect(ctx,aiMCPServer{ID:"fixture",URL:srv.URL,ProtocolVersion:version,AllowedTools:[]string{"lookup"}})
			if err!=nil{t.Fatal(err)}
			defer conn.close()
			if err=conn.initialize(ctx);err!=nil{t.Fatal(err)}
			sdk:=conn.(*aiMCPSDK)
			if got:=sdk.session.InitializeResult().ProtocolVersion;got!=version{t.Fatalf("negotiated %s, want %s",got,version)}
			tools,err:=conn.list(ctx)
			if err!=nil||len(tools)!=1||tools[0].Name!="lookup"{t.Fatalf("discovery: %v %v",tools,err)}
			if _,err=conn.call(ctx,"hidden",json.RawMessage("{}"));err==nil{t.Fatal("unlisted call accepted")}
			result,err:=conn.call(ctx,"lookup",json.RawMessage("{}"))
			if err!=nil||result.Status!="success"||!strings.Contains(result.Output,"fixture-ok")||calls.Load()!=1{t.Fatalf("call: %#v %v count=%d",result,err,calls.Load())}
		})
	}
}

func TestAIMCPSDKHTTPBodyLimit(t *testing.T){
	body:=&aiMCPLimitedBody{ReadCloser:io.NopCloser(strings.NewReader("12345")),remaining:4}
	raw,err:=io.ReadAll(body)
	if string(raw)!="1234"||err==nil{t.Fatalf("body not bounded: %q %v",raw,err)}
	body=&aiMCPLimitedBody{ReadCloser:io.NopCloser(strings.NewReader("1234")),remaining:4}
	raw,err=io.ReadAll(body)
	if string(raw)!="1234"||err!=nil{t.Fatalf("exact limit rejected: %q %v",raw,err)}
}
