package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/hctty27/openshell/internal/store"
)

const aiRequestAttempts = 3
const aiMaxRetryDelay = 10*time.Second

type aiAPIHTTPError struct {
	status int
	detail string
	retryAfter time.Duration
}
func(e *aiAPIHTTPError) Error()string{return fmt.Sprintf("AI API HTTP %d: %s",e.status,e.detail)}

type aiIncompleteStreamError struct{detail string}
func(e *aiIncompleteStreamError) Error()string{return "AI API incomplete stream: "+e.detail}

func aiRetryAfter(value string,now time.Time)time.Duration{
	value=strings.TrimSpace(value)
	if value==""{return 0}
	if seconds,err:=strconv.ParseInt(value,10,64);err==nil&&seconds>=0{
		if seconds>int64(aiMaxRetryDelay/time.Second){return aiMaxRetryDelay+time.Second}
		return time.Duration(seconds)*time.Second
	}
	if date,err:=http.ParseTime(value);err==nil{return max(0,date.Sub(now))}
	return 0
}

func aiTransientRequest(err error)bool{
	if err==nil||errors.Is(err,context.Canceled){return false}
	var api *aiAPIHTTPError
	if errors.As(err,&api){
		if api.status==429{
			lower:=strings.ToLower(api.detail)
			return !strings.Contains(lower,"insufficient_quota")&&!strings.Contains(lower,"billing_hard_limit")&&!strings.Contains(lower,"credit balance")
		}
		switch api.status{case 408,500,502,503,504:return true}
		return false
	}
	var incomplete *aiIncompleteStreamError
	if errors.As(err,&incomplete){return true}
	if errors.Is(err,io.EOF)||errors.Is(err,io.ErrUnexpectedEOF){return true}
	var dns *net.DNSError
	if errors.As(err,&dns){return dns.IsTimeout||dns.IsTemporary}
	var network net.Error
	if errors.As(err,&network)&&network.Timeout(){return true}
	var op *net.OpError
	return errors.As(err,&op)&&(op.Op=="read"||op.Op=="write"||op.Op=="dial")
}

func aiRetryDelay(err error,attempt int) (time.Duration,bool){
	delay:=time.Duration(400<<attempt)*time.Millisecond
	delay+=time.Duration(rand.IntN(200))*time.Millisecond
	var api *aiAPIHTTPError
	if errors.As(err,&api){
		if api.retryAfter>aiMaxRetryDelay{return 0,false}
		delay=max(delay,api.retryAfter)
	}
	return delay,true
}

type aiCompletionAttemptFunc func(context.Context,bool,func(string))(store.AIMessage,int,error)

type aiCompletionCallbacksAttemptFunc func(context.Context,bool,func(string),func(string))(store.AIMessage,int,error)

// Only replay model-generation requests before visible output. No tool is
// executed by this layer. A provider may still charge for repeated generation.
func aiRetryCompletion(ctx context.Context,onDelta func(string),attempt aiCompletionAttemptFunc,wait func(context.Context,time.Duration)error)(store.AIMessage,int,error){
	return aiRetryCompletionWithOptions(ctx,true,onDelta,nil,attempt,wait)
}

func aiRetryCompletionWithOptions(ctx context.Context,initialUsage bool,onDelta func(string),onUsageUnsupported func(),attempt aiCompletionAttemptFunc,wait func(context.Context,time.Duration)error)(store.AIMessage,int,error){
	return aiRetryCompletionWithCallbacks(ctx,initialUsage,onDelta,nil,onUsageUnsupported,
		func(ctx context.Context,usage bool,emit,_ func(string))(store.AIMessage,int,error){
			return attempt(ctx,usage,emit)
		},wait)
}

func aiRetryCompletionWithCallbacks(ctx context.Context,initialUsage bool,onDelta,onReasoning func(string),onUsageUnsupported func(),attempt aiCompletionCallbacksAttemptFunc,wait func(context.Context,time.Duration)error)(store.AIMessage,int,error){
	withUsage:=initialUsage
	for n:=0;n<aiRequestAttempts;n++{
		if err:=ctx.Err();err!=nil{return store.AIMessage{},0,err}
		visible:=false
		emit:=func(delta string){if delta!=""{visible=true;if onDelta!=nil{onDelta(delta)}}}
		emitReasoning:=func(delta string){if delta!=""{visible=true;if onReasoning!=nil{onReasoning(delta)}}}
		msg,usage,err:=attempt(ctx,withUsage,emit,emitReasoning)
		if err==nil{return msg,usage,nil}
		if ctx.Err()!=nil{return store.AIMessage{},0,ctx.Err()}
		if visible{return msg,usage,err}
		var api *aiAPIHTTPError
		// Preserve the existing usage-option fallback but make it typed and
		// subject to the same overall attempt budget.
		if withUsage&&errors.As(err,&api)&&(api.status==400||api.status==422){
			lower:=strings.ToLower(api.detail)
			if strings.Contains(lower,"stream_options")||strings.Contains(lower,"include_usage"){
				withUsage=false
				if onUsageUnsupported!=nil{onUsageUnsupported()}
				if n+1<aiRequestAttempts{continue}
			}
		}
		if n+1==aiRequestAttempts||!aiTransientRequest(err){return msg,usage,err}
		delay,ok:=aiRetryDelay(err,n)
		if !ok{return msg,usage,err}
		if deadline,ok:=ctx.Deadline();ok&&time.Until(deadline)<=delay{return msg,usage,err}
		if err=wait(ctx,delay);err!=nil{return store.AIMessage{},0,err}
	}
	panic("unreachable AI retry loop")
}

func aiWaitRetry(ctx context.Context,delay time.Duration)error{
	timer:=time.NewTimer(delay);defer timer.Stop()
	select{case <-ctx.Done():return ctx.Err();case <-timer.C:return ctx.Err()}
}
