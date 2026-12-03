package main

import (
	"encoding/json"
	"strings"

	"github.com/hctty27/openshell/internal/store"
)

// Compact model-facing copies only. Preserve the entire latest tool batch
// under normal conditions, rather than an arbitrary last three messages.
const aiOlderToolBytes = 1536

func aiToolPreview(s string, limit int) string {
	if len(s) <= limit { return s }
	const marker = "\n[preview: middle omitted]\n"
	if limit <= len(marker)+8 { return utf8Prefix(s,limit) }
	n := (limit-len(marker))/2
	start := len(s)-n
	for start<len(s) && s[start]&0xc0==0x80 { start++ }
	return utf8Prefix(s,n)+marker+s[start:]
}

// Retain small scalar metadata needed for continuing a file or process
// operation. Never present a shortened content field as complete data.
func aiCompactToolOutput(name, output string, limit int) string {
	if len(output)<=limit { return output }
	switch name {
	case "process_start","process_status","process_output","sftp_read","sftp_read_range","sftp_read_chunk","sftp_edit","sftp_search_files","sftp_search_content","sftp_upload","sftp_download","transfer_status":
		var obj map[string]json.RawMessage
		if json.Unmarshal([]byte(output),&obj)==nil && obj!=nil {
			keys:=[]string{"process_id","transfer_id","state","exit_code","elapsed_ms","oldest_offset","end_offset","offset","next_offset","dropped_bytes","revision","start_line","next_line","total_lines","truncated_line","size","modified_unix","eof","scanned_entries","bytes_read","skipped_entries","limited","bytes","total","direction","replacements"}
			result:=map[string]any{"context_compacted":true}
			for _,key:=range keys {
				raw,ok:=obj[key]
				if !ok || len(raw)>256 {continue}
				// The metadata must be scalar. Keep numbers in their exact wire form.
				v:=strings.TrimSpace(string(raw))
				if v==""||v[0]=='{'||v[0]=='[' {continue}
				result[key]=raw
			}
			// Prefer a preview of content, output or matches rather than raw
			// JSON fragments. A preview is not safe input for exact edits.
			for _,key:=range []string{"content","output","matches","detail"}{
				raw,ok:=obj[key];if !ok{continue}
				var value string
				if json.Unmarshal(raw,&value)!=nil {value=string(raw)}
				result["preview_of"]=key
				result["preview"]=aiToolPreview(value,limit/2)
				break
			}
			if raw,err:=json.Marshal(result);err==nil{
				if len(raw)<=limit{return string(raw)}
				delete(result,"preview")
				delete(result,"preview_of")
				// Retaining small continuation metadata is more important
				// than enforcing the preview budget to the exact byte.
				if raw,err=json.Marshal(result);err==nil&&len(raw)<=max(limit,1024){return string(raw)}
			}
		}
	}
	return aiToolPreview(output,limit)
}

// The latest assistant message containing tool calls defines the latest
// batch. Every result in that batch retains its full contents normally.
// Under context pressure the caller may supply an explicit recent limit.
func aiCompactLiveTools(live []store.AIMessage, olderLimit,recentLimit int) {
	latest:=-1
	names:=map[string]string{}
	for i,msg:=range live{
		if msg.Role=="assistant"&&len(msg.ToolCalls)>0{
			latest=i
			for _,call:=range msg.ToolCalls{names[call.ID]=call.Function.Name}
		}
	}
	for i:=range live{
		if live[i].Role!="tool"{continue}
		limit:=olderLimit
		if latest<0||i>latest{limit=recentLimit}
		if limit>0{
			live[i].Content=aiCompactToolOutput(names[live[i].ToolCallID],live[i].Content,limit)
		}
		live[i].Content=aiModelToolResult(live[i])
	}
}
