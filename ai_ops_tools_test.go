package main

import (
	"context"
	"strings"
	"testing"

	"github.com/hctty27/openshell/internal/domain"
	"github.com/hctty27/openshell/internal/store"
)

func TestAIDockerCommandsConstrainArguments(t *testing.T) {
	id:=strings.Repeat("a",64)
	for _,bad:=range []string{"", "abc", "-a", id+"; id", id+"\nwhoami", id+"$(id)", strings.Repeat("g",64)} {
		for _,op:=range []string{"inspect","logs","action"}{
			if _,err:=aiDockerCommand(op,aiToolArguments{ContainerID:bad,LogLines:20,ContainerAction:"start"});err==nil{t.Fatal("invalid ID accepted",op,bad)}
		}
	}
	for _,action:=range []string{"start","stop","restart"}{
		command,err:=aiDockerCommand("action",aiToolArguments{ContainerID:id,ContainerAction:action})
		if err!=nil||command!=aiDockerLocal+"container "+action+" "+id{t.Fatalf("action %q: %q %v",action,command,err)}
	}
	for _,action:=range []string{"rm","exec","restart; id","--help"}{
		if _,err:=aiDockerCommand("action",aiToolArguments{ContainerID:id,ContainerAction:action});err==nil{t.Fatal("invalid action accepted",action)}
	}
	for _,lines:=range []int{-1,0,201}{
		if _,err:=aiDockerCommand("logs",aiToolArguments{ContainerID:id,LogLines:lines});err==nil{t.Fatal("invalid log limit accepted",lines)}
	}
	command,err:=aiDockerCommand("inspect",aiToolArguments{ContainerID:id})
	if err!=nil||strings.Contains(command,".Config")||strings.Contains(command,".Mounts")||strings.Contains(command,".State.Health"){t.Fatalf("unsafe inspect command: %s %v",command,err)}
	for _,op:=range []string{"containers","images","stats"}{
		command,err:=aiDockerCommand(op,aiToolArguments{Command:"arbitrary injected command"})
		if err!=nil||!strings.HasPrefix(command,aiDockerLocal)||strings.Contains(command,"injected"){t.Fatalf("invalid fixed command: %s %v",command,err)}
	}
}

func TestAIOpsApprovalAndIndependentMode(t *testing.T){
	r:=newAIToolRegistry()
	for _,def:=range aiOpsDefinitions(){
		if !def.independentOnly||def.fixedCommand==nil||def.execute==nil{t.Fatal("invalid ops wiring",def.name)}
		for _,mode:=range []string{"auto","review"}{
			want:=def.name=="docker_logs"||def.name=="docker_container_action"
			if got:=def.approval(aiToolPolicyContext{mode:mode}).Required;got!=want{t.Fatalf("%s %s approval=%v want=%v",def.name,mode,got,want)}
		}
	}
	for _,spec:=range r.specs(aiToolSpecContext{terminalMode:true}){
		name:=spec["function"].(map[string]any)["name"].(string)
		if strings.HasPrefix(name,"docker_")||strings.HasPrefix(name,"system_"){t.Fatal("ops tool advertised for terminal",name)}
	}
}

func TestAIOpsRejectInvalidArgumentsBeforeExecution(t *testing.T){
	r:=newAIToolRegistry()
	a:=&App{}
	ref:=domain.ConnectionRef{TabID:"t",SessionID:"s",Generation:1}
	call:=store.AIToolCall{Function:store.AIFunction{Name:"docker_container_action",Arguments:`{"target":"t","container_id":"--help","action":"start"}`}}
	res:=a.executeAIToolWithRegistry(r,context.Background(),"task",call,map[string]domain.ConnectionRef{"t":ref},"auto",nil)
	if res.Status!="failed"||!strings.Contains(res.Output,"container_id"){t.Fatalf("invalid request not rejected: %#v",res)}
}
