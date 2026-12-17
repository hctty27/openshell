package main

import (
	"context"
	"errors"
	"strings"
	"unicode/utf8"

	"github.com/hctty27/openshell/internal/store"
)

const aiFilePageBytes = 16 * 1024
const aiFileEditLimit = 1024 * 1024

type aiFilePage struct {
	Revision string `json:"revision"`
	StartLine int `json:"start_line"`
	NextLine int `json:"next_line"`
	TotalLines int `json:"total_lines"`
	Content string `json:"content"`
	TruncatedLine bool `json:"truncated_line"`
}

func aiPageText(content, revision string, start, count int) (aiFilePage,error) {
	if start < 1 || count < 1 || count > 200 { return aiFilePage{},errors.New("start_line must be positive and line_count must be 1-200") }
	lines := strings.Split(content,"\n")
	if start > len(lines) { return aiFilePage{},errors.New("start_line exceeds file length") }
	out := aiFilePage{Revision:revision,StartLine:start,NextLine:start,TotalLines:len(lines)}
	var buf strings.Builder
	for i:=start-1;i<len(lines)&&i-start+1<count;i++ {
		line:=lines[i]
		if i<len(lines)-1 { line+="\n" }
		if buf.Len()+len(line)>aiFilePageBytes {
			if buf.Len()!=0 { break }
			n:=aiFilePageBytes
			for n>0 && !utf8.RuneStart(line[n]) { n-- }
			buf.WriteString(line[:n])
			out.TruncatedLine=true
			out.NextLine=i+2
			break
		}
		buf.WriteString(line)
		out.NextLine=i+2
	}
	out.Content=buf.String()
	return out,nil
}

// Exact non-overlapping replacement, no fuzzy matching or regular expressions.
func aiEditText(content,oldText,newText string,expected int)(string,error) {
	if oldText=="" || len(oldText)>65536 || len(newText)>65536 ||
		!utf8.ValidString(oldText) || !utf8.ValidString(newText) ||
		strings.ContainsRune(oldText,0) || strings.ContainsRune(newText,0) {
		return "",errors.New("invalid replacement text")
	}
	if expected<1 || expected>100 { return "",errors.New("expected_replacements must be 1-100") }
	if strings.Count(content,oldText)!=expected { return "",errors.New("replacement count mismatch; read the file again and provide exact text and count") }
	size:=int64(len(content))+int64(expected)*(int64(len(newText))-int64(len(oldText)))
	if size>aiFileEditLimit { return "",errors.New("edited document exceeds 1 MiB") }
	return strings.ReplaceAll(content,oldText,newText),nil
}

// Revalidate after approval. A remote writer may still race SFTP operations;
// this check is not a filesystem sandbox.
func aiVerifyFilePath(a *App, ctx context.Context, in aiToolExecutionContext) error {
	canonical,linked,err:=a.sftp.AIResolveRemotePathContext(ctx,in.ref,in.canonicalPath)
	if err!=nil{return err}
	if linked || canonical!=in.canonicalPath { return errors.New("remote path changed after approval; retry with a direct path") }
	return nil
}

func executeAIFilePage(a *App,ctx context.Context,in aiToolExecutionContext) aiToolResult {
	if err:=aiVerifyFilePath(a,ctx,in);err!=nil{return aiToolFailed(err.Error())}
	doc,err:=a.sftp.ReadRemoteTextContext(ctx,in.ref,in.canonicalPath,nil)
	if err!=nil{return aiToolFailed(err.Error())}
	if in.args.Revision!=""&&doc.Revision!=in.args.Revision{return aiToolFailed("file changed; restart reading from the first page")}
	page,err:=aiPageText(doc.Content,doc.Revision,in.args.StartLine,in.args.LineCount)
	if err!=nil{return aiToolFailed(err.Error())}
	return aiProcessResult(page)
}

func executeAIFileEdit(a *App,ctx context.Context,in aiToolExecutionContext) aiToolResult {
	if err:=aiVerifyFilePath(a,ctx,in);err!=nil{return aiToolFailed(err.Error())}
	if len(in.args.Revision)!=64{return aiToolFailed("missing valid revision; read the file first")}
	doc,err:=a.sftp.ReadRemoteTextContext(ctx,in.ref,in.canonicalPath,nil)
	if err!=nil{return aiToolFailed(err.Error())}
	if doc.Revision!=in.args.Revision{return aiToolFailed("file changed; read again before editing")}
	content,err:=aiEditText(doc.Content,in.args.OldText,in.args.NewText,in.args.ExpectedReplacements)
	if err!=nil{return aiToolFailed(err.Error())}
	if err:=ctx.Err();err!=nil{return aiToolFailed(err.Error())}
	if err:=aiVerifyFilePath(a,ctx,in);err!=nil{return aiToolFailed(err.Error())}
	saved,err:=a.sftp.SaveRemoteTextContext(ctx,in.ref,in.canonicalPath,doc.Revision,content)
	if err!=nil{return aiToolFailed(err.Error())}
	return aiProcessResult(map[string]any{"revision":saved.Revision,"size":saved.Size,"replacements":in.args.ExpectedReplacements})
}

func aiSearchPathAllowed(name string)bool {
	if aiPathIsSensitive(name) { return false }
	for _,part:=range strings.Split(name,"/") {
		switch strings.ToLower(part) {
		case ".git",".ssh",".gnupg",".aws",".azure",".kube",".password-store","node_modules","vendor",".venv","__pycache__":return false
		}
	}
	return true
}

func executeAIFileSearch(a *App,ctx context.Context,in aiToolExecutionContext,content bool) aiToolResult {
	if err:=aiVerifyFilePath(a,ctx,in);err!=nil{return aiToolFailed(err.Error())}
	result,err:=a.sftp.AISearch(ctx,in.ref,in.canonicalPath,in.args.Query,content,aiSearchPathAllowed)
	if err!=nil{return aiToolFailed(err.Error())}
	return aiProcessResult(result)
}

func aiFileDefinitions() []aiToolDefinition {
	textField:=func()map[string]any{return map[string]any{"type":"string"}}
	intField:=func(min,max int)map[string]any{return map[string]any{"type":"integer","minimum":min,"maximum":max}}
	makeTool:=func(name,en,zh,title,icon,policyTool string,props map[string]any,required []string,exec func(*App,context.Context,aiToolExecutionContext)aiToolResult)aiToolDefinition {
		return aiToolDefinition{
			name:name,resolveRemotePath:true,sftpTool:true,
			description:func(in aiToolSpecContext)string{return aiPromptText(in.language,en,zh)},
			parameters:func(string)map[string]any{
				fields:=map[string]any{"target":textField(),"path":textField()}
				for k,v:=range props{fields[k]=v}
				return map[string]any{"type":"object","properties":fields,"required":append([]string{"target","path"},required...)}
			},
			presentation:store.AIToolPresentation{Icon:icon,TitleKey:title,DetailArg:"path"},
			approval:func(in aiToolPolicyContext)aiApprovalPolicy{return aiSFTPApprovalPolicy(in.mode,policyTool,in.args.Path,in.canonicalPath,in.sftpLinked,in.args.NeedsConfirmation)},
			execute:exec,
		}
	}
	page:=makeTool("sftp_read_range","Read a page of 1-200 lines from a UTF-8 file up to 1 MiB. Use start_line=1, then next_line and revision. Individual long lines may be truncated.","分段读取不超过 1 MiB 的 UTF-8 文件，每页 1-200 行。首次 start_line=1，后续使用 next_line 和 revision；超长单行可能截断。","readFileRange","file-text","sftp_read",map[string]any{"start_line":intField(1,1048577),"line_count":intField(1,200),"revision":textField()},[]string{"start_line","line_count"},executeAIFilePage)
	edit:=makeTool("sftp_edit","Replace exact text in an existing UTF-8 file up to 1 MiB. Read first, provide revision and exact expected_replacements; ambiguous matches fail. No regex.","精确替换不超过 1 MiB 的 UTF-8 文件。先读取并提供 revision 和预期替换次数；匹配数不符即失败，不支持正则。","editFileBlock","file-pen-line","sftp_write",map[string]any{"revision":textField(),"old_text":textField(),"new_text":textField(),"expected_replacements":intField(1,100),"needs_confirmation":map[string]any{"type":"boolean"},"reason":textField()},[]string{"revision","old_text","new_text","expected_replacements","needs_confirmation"},executeAIFileEdit)
	names:=makeTool("sftp_search_files","Search file and directory names by literal case-insensitive substring under a scoped project directory. Bounded search; skips sensitive paths and symlinks.","在指定项目目录下按字面子串搜索文件和目录名，不区分大小写；限制扫描量，跳过敏感路径和符号链接。","searchFiles","folder-open","sftp_list",map[string]any{"query":textField()},[]string{"query"},func(a *App,ctx context.Context,in aiToolExecutionContext)aiToolResult{return executeAIFileSearch(a,ctx,in,false)})
	search:=makeTool("sftp_search_content","Search literal case-sensitive text in a scoped directory; requires explicit approval because multiple file contents may be sent to the provider. Bounded; skips sensitive paths, symlinks and large/binary files.","在指定目录搜索区分大小写的字面文本；因可能将多文件内容发送给模型，需要明确审批。限制扫描量，跳过敏感路径、符号链接及大文件和二进制文件。","searchFileContent","file-text","sftp_read",map[string]any{"query":textField(),"reason":textField()},[]string{"query"},func(a *App,ctx context.Context,in aiToolExecutionContext)aiToolResult{return executeAIFileSearch(a,ctx,in,true)})
	search.approval=func(in aiToolPolicyContext)aiApprovalPolicy{
		p:=aiSFTPApprovalPolicy(in.mode,"sftp_read",in.args.Path,in.canonicalPath,in.sftpLinked,true)
		if p.Required{return p}
		return aiApprovalPolicy{Required:true,Policy:"unverified"}
	}
	return []aiToolDefinition{page,edit,names,search}
}
