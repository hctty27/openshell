package main

import (
	"context"
	"errors"

	files "github.com/hctty27/openshell/internal/sftp"
	"github.com/hctty27/openshell/internal/store"
)

func aiMutationRequest(operation string,args aiToolArguments) files.AIMutation {
	return files.AIMutation{Operation:operation,Path:args.Path,Destination:args.Destination,Content:args.Content,Mode:args.Permissions}
}

func aiMutationApproval(in aiToolPolicyContext) aiApprovalPolicy {
	// New names, moves, removals and permission changes are all explicit
	// user decisions; the model cannot waive approval in either mode.
	if aiPathIsSensitive(in.args.Path)||aiPathIsSensitive(in.args.Destination){
		return aiApprovalPolicy{Required:true,Policy:"sensitive"}
	}
	return aiApprovalPolicy{Required:true,Policy:"write"}
}

func aiMutationDefinitions() []aiToolDefinition {
	field:=func()map[string]any{return map[string]any{"type":"string"}}
	tool:=func(name,operation,en,zh,title,icon string,extra map[string]any,required []string)aiToolDefinition{
		return aiToolDefinition{
			name:name, mutationOperation:operation, sftpTool:true,
			description:func(in aiToolSpecContext)string{return aiPromptText(in.language,en,zh)},
			parameters:func(string)map[string]any{
				fields:=map[string]any{"target":field(),"path":field(),"reason":field()}
				for k,v:=range extra{fields[k]=v}
				return map[string]any{"type":"object","properties":fields,"required":append([]string{"target","path","reason"},required...)}
			},
			presentation:store.AIToolPresentation{Icon:icon,TitleKey:title,DetailArg:"path"},
			approval:aiMutationApproval,
			execute:func(a *App,ctx context.Context,in aiToolExecutionContext)aiToolResult{
				if err:=a.sftp.AIMutate(ctx,in.ref,aiMutationRequest(operation,in.args));err!=nil{
					var uncertain *files.AIMutationUnconfirmedError
					if errors.As(err,&uncertain){return aiToolResult{Status:"unknown",Output:"SFTP operation not confirmed; inspect the remote state before another action: "+aiReadableError(err.Error())}}
					return aiToolFailed(err.Error())
				}
				return aiProcessResult(map[string]any{"operation":operation,"path":in.args.Path,"destination":in.args.Destination})
			},
		}
	}
	return []aiToolDefinition{
		tool("sftp_create_file","create","Create a new UTF-8 file (maximum 64 KiB) under an existing direct parent. Never overwrites. Requires approval. New files use mode 0600.","在已存在的直接父目录下创建 UTF-8 文件（最多 64 KiB），不覆盖已有文件，需审批，新文件权限为 0600。","createFile","file-pen-line",map[string]any{"content":field()},[]string{"content"}),
		tool("sftp_mkdir","mkdir","Create one directory under an existing direct parent. Requires approval; no recursive creation.","在已存在的直接父目录下创建单个目录，需审批，不递归创建。","createDirectory","folder-open",nil,nil),
		tool("sftp_move","move","Move or rename a regular file or directory to a new absolute path. Destination must not exist; requires approval.","移动或重命名普通文件或目录至新绝对路径，目标不能存在，需审批。","moveFile","file-text",map[string]any{"destination":field()},[]string{"destination"}),
		tool("sftp_delete","delete","Delete one regular file or empty directory. No recursive deletion and no symlinks. Always requires approval.","删除单个普通文件或空目录，不递归删除，不操作符号链接，始终需审批。","deleteFile","file-text",nil,nil),
		tool("sftp_chmod","chmod","Change permission bits on one regular file or directory using 3 or 4 octal digits, no special bits. Requires approval.","使用 3 或 4 位八进制权限修改单个普通文件或目录，不支持特殊权限位，需审批。","changeFilePermissions","file-pen-line",map[string]any{"permissions":field()},[]string{"permissions"}),
	}
}
