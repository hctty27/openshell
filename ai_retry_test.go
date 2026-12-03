package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/hctty27/openshell/internal/store"
)

func TestAIRetryCompletionPolicy(t *testing.T){
	for _,tc:=range []struct{name string;first error;visible bool;want int}{
		{"rate limit",&aiAPIHTTPError{status:429},false,2},
		{"gateway",&aiAPIHTTPError{status:502},false,2},
		{"incomplete",&aiIncompleteStreamError{detail:"missing marker"},false,2},
		{"unauthorized",&aiAPIHTTPError{status:401},false,1},
		{"quota",&aiAPIHTTPError{status:429,detail:"insufficient_quota"},false,1},
		{"long wait",&aiAPIHTTPError{status:429,retryAfter:11*time.Second},false,1},
		{"visible output",&aiIncompleteStreamError{detail:"disconnected"},true,1},
	}{
		t.Run(tc.name,func(t *testing.T){
			attempts,waits:=0,0
			msg,_,err:=aiRetryCompletion(context.Background(),func(string){},func(_ context.Context,_ bool,emit func(string))(store.AIMessage,int,error){
				attempts++
				if attempts==1{if tc.visible{emit("partial")};return store.AIMessage{},0,tc.first}
				return store.AIMessage{Content:"ok"},10,nil
			},func(_ context.Context,d time.Duration)error{waits++;if d<400*time.Millisecond{t.Fatal("missing backoff")};return nil})
			if attempts!=tc.want||waits!=tc.want-1{t.Fatalf("attempts=%d waits=%d",attempts,waits)}
			if tc.want==2&&(err!=nil||msg.Content!="ok"){t.Fatalf("recovery: %v %v",msg,err)}
			if tc.want==1&&err==nil{t.Fatal("permanent or visible failure hidden")}
		})
	}
}

func TestAIRetryBudgetAndUsageFallback(t *testing.T){
	attempts:=0
	_,_,err:=aiRetryCompletion(context.Background(),nil,func(_ context.Context,usage bool,_ func(string))(store.AIMessage,int,error){
		attempts++
		if attempts==1{
			if !usage{t.Fatal("missing initial usage option")}
			return store.AIMessage{},0,&aiAPIHTTPError{status:400,detail:"stream_options unsupported"}
		}
		if usage{t.Fatal("usage option retried after rejection")}
		return store.AIMessage{},0,&aiAPIHTTPError{status:503}
	},func(context.Context,time.Duration)error{return nil})
	if err==nil||attempts!=aiRequestAttempts{t.Fatalf("retry budget: %d %v",attempts,err)}
	ctx,cancel:=context.WithCancel(context.Background())
	attempts=0
	_,_,err=aiRetryCompletion(ctx,nil,func(context.Context,bool,func(string))(store.AIMessage,int,error){
		attempts++;return store.AIMessage{},0,&aiAPIHTTPError{status:503}
	},func(ctx context.Context,_ time.Duration)error{cancel();return ctx.Err()})
	if !errors.Is(err,context.Canceled)||attempts!=1{t.Fatalf("cancellation: %d %v",attempts,err)}
	now:=time.Now().UTC().Truncate(time.Second)
	if aiRetryAfter("3",now)!=3*time.Second||aiRetryAfter(now.Add(5*time.Second).Format(http.TimeFormat),now)!=5*time.Second||aiRetryAfter("999999999",now)<=aiMaxRetryDelay{t.Fatal("Retry-After parsing")}
}

func TestAIStreamRejectsIncompleteOrAmbiguousToolCalls(t *testing.T){
	call:=`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call-1","type":"function","function":{"name":"ssh_exec","arguments":"{\"target\":\"s1\",\"command\":\"uptime\"}"}}]}}]}`
	duplicate:=strings.ReplaceAll(strings.ReplaceAll(call,`"index":0`,`"index":1`),"uptime","whoami")
	gap:=strings.ReplaceAll(call,`"index":0`,`"index":2`)
	finish:=`data: {"choices":[{"delta":{},"finish_reason":"tool_calls"}]}`
	for _,tc:=range []struct{name,body string;success bool}{
		{"done",call+"\ndata: [DONE]\n",true},
		{"finish without done",call+"\n"+finish+"\n",true},
		{"disconnect",call+"\n",false},
		{"duplicate ID",call+"\n"+duplicate+"\ndata: [DONE]\n",false},
		{"missing index",gap+"\ndata: [DONE]\n",false},
		{"invalid JSON",call+"\ndata: {bad json}\ndata: [DONE]\n",false},
		{"incomplete arguments",strings.ReplaceAll(call,`uptime\"}`,`uptime`)+"\ndata: [DONE]\n",false},
		{"length",call+"\ndata: {\"choices\":[{\"delta\":{},\"finish_reason\":\"length\"}]}\ndata: [DONE]\n",false},
	}{
		t.Run(tc.name,func(t *testing.T){
			srv:=httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter,_ *http.Request){w.Header().Set("Content-Type","text/event-stream");fmt.Fprint(w,tc.body)}));defer srv.Close()
			msg,_,err:=requestAICompletionAttempt(context.Background(),srv.URL,"key","model",nil,nil,func(string){},true)
			if tc.success{if err!=nil||len(msg.ToolCalls)!=1{t.Fatalf("valid stream rejected: %#v %v",msg,err)}}else if err==nil||len(msg.ToolCalls)>0{t.Fatalf("unsafe stream returned executable calls: %#v %v",msg,err)}
		})
	}
}
