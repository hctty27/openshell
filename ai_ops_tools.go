package main

import (
	"context"
	"errors"
	"fmt"
	"regexp"

	"github.com/hctty27/openshell/internal/store"
)

// These commands are generated exclusively by the backend. The model cannot
// supply shell syntax, CLI flags, Docker templates, daemon URLs or contexts.
const aiDockerLocal = "docker --host unix:///var/run/docker.sock "
var aiDockerContainerID = regexp.MustCompile("^[0-9a-f]{64}$")

func aiDockerID(args aiToolArguments)(string,error){
	if !aiDockerContainerID.MatchString(args.ContainerID){
		return "",errors.New("container_id must be the full 64-character hexadecimal ID from docker_containers")
	}
	return args.ContainerID,nil
}

func aiDockerCommand(operation string,args aiToolArguments)(string,error){
	switch operation {
	case "containers":
		return aiDockerLocal+"container ls --all --no-trunc --format '{{.ID}}\\t{{.Names}}\\t{{.Image}}\\t{{.Status}}\\t{{.Ports}}'",nil
	case "images":
		return aiDockerLocal+"image ls --no-trunc --format '{{.ID}}\\t{{.Repository}}\\t{{.Tag}}\\t{{.Size}}'",nil
	case "stats":
		return aiDockerLocal+"container stats --no-stream --format '{{json .}}'",nil
	}
	id,err:=aiDockerID(args)
	if err!=nil{return "",err}
	switch operation{
	case "inspect":
		// Avoid Config.Env, labels, mounts, health check output and full inspect.
		return aiDockerLocal+"container inspect --format 'id={{.Id}} name={{.Name}} image={{.Image}} status={{.State.Status}} exit_code={{.State.ExitCode}} oom_killed={{.State.OOMKilled}} restart_count={{.RestartCount}}' "+id,nil
	case "logs":
		lines:=args.LogLines
		if lines<1||lines>200{return "",errors.New("lines must be 1-200")}
		return fmt.Sprintf("%scontainer logs --tail %d --timestamps %s",aiDockerLocal,lines,id),nil
	case "action":
		switch args.ContainerAction{
		case "start","stop","restart":
			return aiDockerLocal+"container "+args.ContainerAction+" "+id,nil
		default:return "",errors.New("action must be start, stop or restart")
		}
	default:return "",errors.New("unsupported Docker operation")
	}
}

func aiOpsReadApproval(_ aiToolPolicyContext)aiApprovalPolicy{
	// These fixed, bounded inspection commands have no model-controlled
	// flags or arguments that change their read-only behavior. Sensitive logs
	// and lifecycle actions override this policy with mandatory approval.
	return aiApprovalPolicy{}
}

func aiOpsDefinitions() []aiToolDefinition{
	str:=func()map[string]any{return map[string]any{"type":"string"}}
	id:=func()map[string]any{return map[string]any{"type":"string","pattern":"^[0-9a-f]{64}$","description":"Full container ID returned by docker_containers"}}
	makeTool:=func(name,en,zh,title,detail string,fields map[string]any,required []string,build func(aiToolArguments)(string,error))aiToolDefinition{
		return aiToolDefinition{
			name:name,independentOnly:true,fixedCommand:build,
			description:func(in aiToolSpecContext)string{return aiPromptText(in.language,en,zh)},
			parameters:func(string)map[string]any{
				props:=map[string]any{"target":str()}
				for k,v:=range fields{props[k]=v}
				return map[string]any{"type":"object","properties":props,"required":append([]string{"target"},required...),"additionalProperties":false}
			},
			presentation:store.AIToolPresentation{Icon:"terminal",TitleKey:title,DetailArg:detail},
			approval:aiOpsReadApproval,
			execute:func(a *App,ctx context.Context,in aiToolExecutionContext)aiToolResult{
				if a.ssh==nil{return aiToolFailed("SSH unavailable")}
				command,err:=build(in.args)
				if err!=nil{return aiToolFailed(err.Error())}
				return a.executeAICommand(ctx,in.ref,command)
			},
		}
	}
	fixed:=func(command string)func(aiToolArguments)(string,error){
		return func(aiToolArguments)(string,error){return command,nil}
	}
	docker:=func(operation string)func(aiToolArguments)(string,error){
		return func(args aiToolArguments)(string,error){return aiDockerCommand(operation,args)}
	}
	overview:=makeTool("system_overview","Inspect Linux kernel, CPU count, load, uptime, memory and swap. CPU load is not instantaneous utilization.","巡检 Linux 内核、CPU 核数、负载、运行时间、内存及 Swap；负载不等于瞬时 CPU 使用率。","systemOverview","",nil,nil,fixed("LC_ALL=C uname -srm && LC_ALL=C uptime && getconf _NPROCESSORS_ONLN && LC_ALL=C free -k"))
	disk:=makeTool("system_disk","Inspect filesystem capacity and mount points (KiB).","查看文件系统容量和挂载点（KiB）。","systemDisk","",nil,nil,fixed("LC_ALL=C df -Pk"))
	processes:=makeTool("system_processes","List Linux processes sorted by CPU with PID, CPU, memory and executable name, without command-line arguments.","按 CPU 占用排序查看 Linux 进程，返回 PID、CPU、内存及程序名，不读取命令行参数。","systemProcesses","",nil,nil,fixed("LC_ALL=C ps -eo pid,pcpu,pmem,rss,comm --sort=-pcpu"))
	network:=makeTool("system_network","Inspect listening TCP/UDP sockets with numeric addresses, without process command lines.","查看 TCP/UDP 监听端口和数字地址，不读取进程命令行。","systemNetwork","",nil,nil,fixed("LC_ALL=C ss -lntu"))
	containers:=makeTool("docker_containers","List all containers on the remote Linux host's local Docker socket, including full IDs. Does not expose command arguments or environment variables.","通过远端 Linux 本机 Docker socket 列出所有容器和完整 ID，不返回命令参数及环境变量。","dockerContainers","",nil,nil,docker("containers"))
	images:=makeTool("docker_images","List local Docker images, tags and sizes.","查看本机 Docker 镜像、标签和大小。","dockerImages","",nil,nil,docker("images"))
	stats:=makeTool("docker_stats","Get a single resource usage snapshot for running Docker containers; does not follow a live stream.","获取运行中 Docker 容器的单次资源使用快照，不持续跟踪。","dockerStats","",nil,nil,docker("stats"))
	inspect:=makeTool("docker_inspect","Inspect a container's selected state fields only, not its environment, mounts or full configuration.","只查看容器状态字段，不返回环境变量、挂载或完整配置。","dockerInspect","container_id",map[string]any{"container_id":id()},[]string{"container_id"},docker("inspect"))
	logs:=makeTool("docker_logs","Read the last 1-200 log lines. Requires approval because logs may contain credentials or personal data.","读取最后 1-200 行容器日志。日志可能含凭据或个人信息，必须审批。","dockerLogs","container_id",map[string]any{"container_id":id(),"lines":map[string]any{"type":"integer","minimum":1,"maximum":200},"reason":str()},[]string{"container_id","lines","reason"},docker("logs"))
	logs.approval=func(aiToolPolicyContext)aiApprovalPolicy{return aiApprovalPolicy{Required:true,Policy:"sensitive"}}
	action:=makeTool("docker_container_action","Start, stop or restart exactly one container by full ID. Always requires explicit approval. Verify state with docker_inspect afterwards.","按完整 ID 启动、停止或重启单个容器。始终需要明确审批，之后使用 docker_inspect 核验状态。","dockerContainerAction","container_id",map[string]any{"container_id":id(),"action":map[string]any{"type":"string","enum":[]string{"start","stop","restart"}},"reason":str()},[]string{"container_id","action","reason"},docker("action"))
	action.approval=func(aiToolPolicyContext)aiApprovalPolicy{return aiApprovalPolicy{Required:true,Policy:"dangerous"}}
	return []aiToolDefinition{overview,disk,processes,network,containers,images,stats,inspect,logs,action}
}
