package main

import (
	"context"
	"errors"
	"path/filepath"
	"sync"
	"time"

	"github.com/hctty27/openshell/internal/domain"
	files "github.com/hctty27/openshell/internal/sftp"
	"github.com/hctty27/openshell/internal/store"
)

type aiTransfers struct {
	mu sync.Mutex
	owned map[string]domain.ConnectionRef
}
func (m *aiTransfers) add(id string,ref domain.ConnectionRef){
	m.mu.Lock();defer m.mu.Unlock()
	if m.owned==nil{m.owned=map[string]domain.ConnectionRef{}}
	m.owned[id]=ref
}
func (m *aiTransfers) count()int{m.mu.Lock();defer m.mu.Unlock();return len(m.owned)}
func (m *aiTransfers) owns(id string,ref domain.ConnectionRef)bool{
	m.mu.Lock();defer m.mu.Unlock()
	actual,ok:=m.owned[id];return ok&&actual==ref
}
func(m *aiTransfers) active(manager *files.Manager)bool{
	m.mu.Lock();defer m.mu.Unlock()
	for id,ref:=range m.owned{
		for _,task:=range manager.Transfers(ref){
			if task.ID==id&&(task.Status=="queued"||task.Status=="running"){return true}
		}
	}
	return false
}
func aiTransferResult(task files.Task)aiToolResult{
	// Do not send local filenames, local paths, or OS errors to the model.
	result:=map[string]any{"transfer_id":task.ID,"state":task.Status,"bytes":task.Bytes,"total":task.Total,"direction":task.Direction}
	if task.Status=="failed"{result["detail"]="Transfer failed; see the OpenShell transfer center for the local error."}
	out:=aiProcessResult(result)
	switch task.Status {
	case "failed":
		// A failed transfer may have left a partial destination. Inspect before replay.
		out.Status="unknown"
	case "cancelled":
		out.Status="cancelled"
	case "queued","running","completed":
		out.Status="success"
	default:
		out.Status="unknown"
	}
	return out
}
func executeAITransferStart(a *App,_ context.Context,in aiToolExecutionContext,direction string)aiToolResult{
	if in.transfers.count()>=8{return aiToolFailed("AI task transfer limit reached")}
	if err:=in.taskContext.Err();err!=nil{return aiToolFailed(err.Error())}
	var src,dst string
	if direction=="upload"{
		if a.pickAIUploadFile==nil{return aiToolFailed("native upload file picker unavailable")}
		local,err:=a.pickAIUploadFile()
		if err!=nil||local==""{return aiToolFailed("User did not select a local file. Do not retry without asking.")}
		src,dst=local,in.args.Path
	}else{
		if a.pickDirectory==nil{return aiToolFailed("native download directory picker unavailable")}
		name,err:=files.AIDownloadName(in.args.Path)
		if err!=nil{return aiToolFailed(err.Error())}
		local,err:=a.pickDirectory()
		if err!=nil||local==""{return aiToolFailed("User did not select a local directory. Do not retry without asking.")}
		src,dst=in.args.Path,filepath.Join(local,name)
	}
	if err:=in.taskContext.Err();err!=nil{return aiToolFailed(err.Error())}
	task,err:=a.sftp.StartAIFileTransfer(in.ref,direction,src,dst)
	if err!=nil{return aiToolFailed("Could not queue file transfer; see OpenShell for details.")}
	in.transfers.add(task.ID,in.ref)
	context.AfterFunc(in.taskContext,func(){_ = a.sftp.Cancel(task.ID)})
	return aiTransferResult(task)
}
func executeAITransferStatus(a *App,ctx context.Context,in aiToolExecutionContext)aiToolResult{
	if a.sftp==nil||!in.transfers.owns(in.args.TransferID,in.ref){return aiToolFailed("Unknown or unauthorized transfer")}
	wait,err:=aiProcessWait(in.args.WaitMS)
	if err!=nil{return aiToolFailed(err.Error())}
	timer:=time.NewTimer(wait);defer timer.Stop()
	ticker:=time.NewTicker(250*time.Millisecond);defer ticker.Stop()
	for{
		var task files.Task
		for _,item:=range a.sftp.Transfers(in.ref){if item.ID==in.args.TransferID{task=item;break}}
		if task.ID==""{return aiToolFailed("Transfer record is no longer available")}
		if task.Status!="queued"&&task.Status!="running"{return aiTransferResult(task)}
		select{
		case <-ctx.Done():return aiToolFailed(ctx.Err().Error())
		case <-timer.C:return aiTransferResult(task)
		case <-ticker.C:
		}
	}
}
func aiTransferApproval(in aiToolPolicyContext)aiApprovalPolicy{
	if aiPathIsSensitive(in.args.Path){return aiApprovalPolicy{Required:true,Policy:"sensitive"}}
	return aiApprovalPolicy{Required:true,Policy:"write"}
}
func (a *App) aiValidateTransfer(ctx context.Context,ref domain.ConnectionRef,direction,name string)error{
	if a.sftp==nil{return errors.New("SFTP unavailable")}
	if direction=="upload"{return a.sftp.AIValidateMutation(ctx,ref,files.AIMutation{Operation:"mkdir",Path:name})}
	resolved,linked,err:=a.sftp.AIResolveRemotePathContext(ctx,ref,name)
	if err!=nil{return err}
	if linked||resolved!=name{return errors.New("download requires a direct canonical remote path")}
	_,err=files.AIDownloadName(name)
	return err
}
func executeAIFileChunk(a *App,ctx context.Context,in aiToolExecutionContext)aiToolResult{
	chunk,err:=a.sftp.AIReadChunk(ctx,in.ref,in.canonicalPath,in.args.Offset,in.args.ByteLength,in.args.Tail,in.args.ExpectedSize,in.args.ExpectedModified)
	if err!=nil{return aiToolFailed(err.Error())}
	return aiProcessResult(chunk)
}
func aiTransferDefinitions()[]aiToolDefinition{
	str:=func()map[string]any{return map[string]any{"type":"string"}}
	integer:=func(min,max int)map[string]any{return map[string]any{"type":"integer","minimum":min,"maximum":max}}
	makeTool:=func(name,en,zh,title,detail string,props map[string]any,required []string,execute func(*App,context.Context,aiToolExecutionContext)aiToolResult)aiToolDefinition{
		return aiToolDefinition{name:name,sftpTool:true,description:func(in aiToolSpecContext)string{return aiPromptText(in.language,en,zh)},parameters:func(string)map[string]any{
			fields:=map[string]any{"target":str()};for k,v:=range props{fields[k]=v}
			return map[string]any{"type":"object","properties":fields,"required":append([]string{"target"},required...)}
		},presentation:store.AIToolPresentation{Icon:"file-text",TitleKey:title,DetailArg:detail},execute:execute,approval:aiProcessApproval}
	}
	chunk:=makeTool("sftp_read_chunk","Read up to 16 KiB of UTF-8 text directly by byte offset, or tail=true from the end of a large file. Use next_offset for pagination and expected_size/expected_modified from the prior page to detect changes; these are not a content revision.","按字节偏移读取最多 16 KiB UTF-8 文本，或 tail=true 读取大文件尾部。后续用 next_offset、expected_size、expected_modified 检查变化；这不是内容 revision。","readFileChunk","path",map[string]any{"path":str(),"offset":map[string]any{"type":"integer","minimum":0},"length":integer(1,16384),"tail":map[string]any{"type":"boolean"},"expected_size":map[string]any{"type":"integer","minimum":0},"expected_modified":map[string]any{"type":"integer"}},[]string{"path","offset","length"},executeAIFileChunk)
	chunk.resolveRemotePath=true
	chunk.approval=func(in aiToolPolicyContext)aiApprovalPolicy{return aiSFTPApprovalPolicy(in.mode,"sftp_read",in.args.Path,in.canonicalPath,in.sftpLinked,in.args.NeedsConfirmation)}
	upload:=makeTool("sftp_upload","Upload one file chosen by the user in a native picker to a new remote absolute file path. Requires approval. Do not provide a local path; never overwrite. Poll transfer_status.","用户通过系统文件选择器选择单个本地文件，上传至新的远端绝对文件路径。需审批；禁止提供本地路径，不覆盖。使用 transfer_status 查询。","uploadFile","path",map[string]any{"path":str(),"reason":str()},[]string{"path","reason"},func(a *App,ctx context.Context,in aiToolExecutionContext)aiToolResult{return executeAITransferStart(a,ctx,in,"upload")})
	upload.transferDirection="upload";upload.approval=aiTransferApproval
	download:=makeTool("sftp_download","Download one remote regular file into a directory chosen by the user in a native picker; keep the basename. Requires approval. Never overwrite. Poll transfer_status.","下载单个远端普通文件至用户通过系统选择器指定的本地目录，保留文件名。需审批，不覆盖。使用 transfer_status 查询。","downloadFile","path",map[string]any{"path":str(),"reason":str()},[]string{"path","reason"},func(a *App,ctx context.Context,in aiToolExecutionContext)aiToolResult{return executeAITransferStart(a,ctx,in,"download")})
	download.transferDirection="download";download.approval=aiTransferApproval
	status:=makeTool("transfer_status","Check a transfer started by this task on this exact connection. Only state=completed confirms success. May wait up to 30 seconds.","检查本任务在此连接启动的传输。仅 state=completed 确认成功，最多等待 30 秒。","transferStatus","transfer_id",map[string]any{"transfer_id":str(),"wait_ms":integer(0,30000)},[]string{"transfer_id"},executeAITransferStatus)
	return []aiToolDefinition{chunk,upload,download,status}
}
