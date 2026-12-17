package sftp

import (
    "bytes"
    "context"
    "crypto/sha256"
    "encoding/hex"
    "io"
    "os"
    "path"
    "path/filepath"
    "sort"
    "strings"
    "time"
    "unicode/utf8"

    "github.com/hctty27/openshell/internal/apperror"
    "github.com/hctty27/openshell/internal/domain"
    pkg "github.com/pkg/sftp"
)

const maxEditSize int64 = 1024 * 1024

// The SFTP client reads larger files in parallel. Cap the destination buffer
// because a remote file may grow between Lstat and the actual read.
type limitedDocumentWriter struct { bytes.Buffer }

func (w *limitedDocumentWriter) Write(data []byte) (int, error) {
    if int64(w.Len())+int64(len(data)) > maxEditSize {
        return 0, apperror.New("sftpAdvancedFileExceedsTextEditorLimit", nil)
    }
    return w.Buffer.Write(data)
}
const maxSyncEntries = 4000

// RemoteDocument uses optimistic concurrency: only the version read can be saved.
type RemoteDocument struct {
    Path string `json:"path"`
    Content string `json:"content"`
    Revision string `json:"revision"`
    Size int64 `json:"size"`
}

type documentReader struct {
    ctx context.Context
    source io.Reader
}

func (r documentReader) Read(p []byte) (int, error) {
    if err := r.ctx.Err(); err != nil { return 0, err }
    return r.source.Read(p)
}

type documentWriter struct {
    ctx context.Context
    target io.Writer
}

func (w documentWriter) Write(p []byte) (int, error) {
    if err := w.ctx.Err(); err != nil { return 0, err }
    return w.target.Write(p)
}

func recordReadStage(record func(string, time.Duration), stage string, started time.Time) {
    if record != nil { record(stage, time.Since(started)) }
}

func loadDocument(c *pkg.Client, name string) (RemoteDocument, error) {
    return loadDocumentContext(context.Background(), c, name, nil)
}

func loadDocumentContext(ctx context.Context, c *pkg.Client, name string, record func(string, time.Duration)) (RemoteDocument, error) {
    if err := ctx.Err(); err != nil { return RemoteDocument{}, err }
    started := time.Now()
    info, err := c.Lstat(name)
    recordReadStage(record, "stat", started)
    if err != nil { return RemoteDocument{}, err }
    if !info.Mode().IsRegular() { return RemoteDocument{}, apperror.New("sftpAdvancedOnlyRegularTextFilesCanBeEdited", nil) }
    if info.Size() > maxEditSize { return RemoteDocument{}, apperror.New("sftpTextEditorLimit", map[string]any{"limit": maxEditSize}) }
    if err := ctx.Err(); err != nil { return RemoteDocument{}, err }

    started = time.Now()
    f, err := c.Open(name)
    recordReadStage(record, "open", started)
    if err != nil { return RemoteDocument{}, err }
    defer func() {
        started := time.Now()
        _ = f.Close()
        recordReadStage(record, "close", started)
    }()

    if err := ctx.Err(); err != nil { return RemoteDocument{}, err }
    started = time.Now()
    var content []byte
    if info.Size() <= 32*1024 {
        // ReadAt requests the known file size plus one byte in a single small-file read.
        // If the file has grown since Lstat, fall back to a bounded full read.
        content = make([]byte, int(info.Size())+1)
        n, readErr := f.ReadAt(content, 0)
        if readErr != nil && readErr != io.EOF { err = readErr } else if n == len(content) {
            content, err = io.ReadAll(io.LimitReader(documentReader{ctx: ctx, source: f}, maxEditSize+1))
        } else {
            content = content[:n]
        }
    } else {
        // Preserve pipelined SFTP reads for larger text files on high-latency links.
        writer := &limitedDocumentWriter{}
        _, err = f.WriteTo(documentWriter{ctx: ctx, target: writer})
        content = writer.Bytes()
    }
    recordReadStage(record, "read", started)
    if err != nil { return RemoteDocument{}, err }
    if err := ctx.Err(); err != nil { return RemoteDocument{}, err }
    if int64(len(content)) > maxEditSize { return RemoteDocument{}, apperror.New("sftpAdvancedFileExceedsTextEditorLimit", nil) }
    if !utf8.Valid(content) || strings.IndexByte(string(content), 0) >= 0 { return RemoteDocument{}, apperror.New("sftpAdvancedNotAUTF8TextFile", nil) }
    digest := sha256.Sum256(content)
    return RemoteDocument{Path: name, Content: string(content), Revision: hex.EncodeToString(digest[:]), Size: int64(len(content))}, nil
}

func (m *Manager) ReadRemoteText(ref domain.ConnectionRef, name string) (RemoteDocument, error) {
    return m.ReadRemoteTextContext(context.Background(), ref, name, nil)
}

func (m *Manager) ReadRemoteTextContext(ctx context.Context, ref domain.ConnectionRef, name string, record func(string, time.Duration)) (RemoteDocument, error) {
    if err := validate("remote", name); err != nil { return RemoteDocument{}, err }
    if err := ctx.Err(); err != nil { return RemoteDocument{}, err }
    started := time.Now()
    c, release, err := m.borrowRemote(ref)
    recordReadStage(record, "pool", started)
    if err != nil { return RemoteDocument{}, err }
    defer release()
    return loadDocumentContext(ctx, c, name, record)
}

func (m *Manager) SaveRemoteText(ref domain.ConnectionRef, name, expectedRevision, content string) (RemoteDocument,error) {
    return m.SaveRemoteTextContext(context.Background(), ref, name, expectedRevision, content)
}

func (m *Manager) SaveRemoteTextContext(ctx context.Context, ref domain.ConnectionRef, name, expectedRevision, content string) (RemoteDocument,error) {
    if err := ctx.Err(); err != nil { return RemoteDocument{}, err }
    if err:=protectRoot("remote",name);err!=nil {return RemoteDocument{},err}
    if !utf8.ValidString(content) || strings.ContainsRune(content,0) || int64(len(content))>maxEditSize {
        return RemoteDocument{},apperror.New("sftpAdvancedInvalidUTF8TextOrFileSizeExceeds1MiB",nil)
    }
    if len(expectedRevision)!=64 {return RemoteDocument{},apperror.New("sftpAdvancedMissingValidFileRevision",nil)}
    c,release,err:=m.borrowRemote(ref)
    if err!=nil{return RemoteDocument{},err}
    defer release()
    original,err:=loadDocumentContext(ctx,c,name,nil)
    if err!=nil{return RemoteDocument{},err}
    if original.Revision!=expectedRevision {return RemoteDocument{},apperror.New("sftpAdvancedRemoteFileChangedSinceItWasOpenedReloadBeforeSaving",nil)}
    if err := ctx.Err(); err != nil { return RemoteDocument{}, err }
    info,err:=c.Stat(name)
    if err!=nil{return RemoteDocument{},err}
    if err := ctx.Err(); err != nil { return RemoteDocument{}, err }
    suffix := domain.NewID()
    temp:=name+".openshell-edit-"+suffix+".tmp"
    out,err:=c.OpenFile(temp,os.O_CREATE|os.O_EXCL|os.O_WRONLY)
    if err!=nil{return RemoteDocument{},err}
    defer c.Remove(temp)
    _,writeErr:=io.Copy(documentWriter{ctx: ctx, target: out}, strings.NewReader(content))
    closeErr:=out.Close()
    if writeErr!=nil{return RemoteDocument{},writeErr}
    if closeErr!=nil{return RemoteDocument{},closeErr}
    if err := ctx.Err(); err != nil { return RemoteDocument{}, err }
    if err=c.Chmod(temp,info.Mode().Perm());err!=nil{return RemoteDocument{},err}
    // Re-check before atomic replacement. Concurrent edits from the same app
    // are serialized by the caller; unrelated writers may still race the rename.
    current,err:=loadDocumentContext(ctx,c,name,nil)
    if err!=nil{return RemoteDocument{},err}
    if current.Revision!=expectedRevision {return RemoteDocument{},apperror.New("sftpAdvancedRemoteFileChangedDuringSave",nil)}
    if err := ctx.Err(); err != nil { return RemoteDocument{}, err }
    if err=c.PosixRename(temp,name);err!=nil{return RemoteDocument{},apperror.Wrap("sftpAtomicReplaceFailed",err,nil)}
    digest:=sha256.Sum256([]byte(content))
    return RemoteDocument{Path:name,Content:content,Revision:hex.EncodeToString(digest[:]),Size:int64(len(content))},nil
}

type SyncAction struct {
    Relative string `json:"relative"`
    Source string `json:"source"`
    Destination string `json:"destination"`
    Operation string `json:"operation"`
    Reason string `json:"reason"`
    Size int64 `json:"size"`
}
type SyncPreview struct {
    Direction string `json:"direction"`
    LocalDir string `json:"localDir"`
    RemoteDir string `json:"remoteDir"`
    Actions []SyncAction `json:"actions"`
    Skipped int `json:"skipped"`
    Bytes int64 `json:"bytes"`
}
type syncInfo struct {
    isDir bool
    size int64
    modified time.Time
}

// SyncPreview is deliberately non-destructive. It never proposes deletions.
func (m *Manager) PreviewSync(ref domain.ConnectionRef, direction, localDir, remoteDir string) (SyncPreview,error) {
    if direction!="upload" && direction!="download" {return SyncPreview{},apperror.New("sftpAdvancedUnsupportedSynchronizationDirection",nil)}
    if err:=validate("local",localDir);err!=nil{return SyncPreview{},err}
    if err:=validate("remote",remoteDir);err!=nil{return SyncPreview{},err}
    c,release,err:=m.borrowRemote(ref)
    if err!=nil{return SyncPreview{},err}
    defer release()
    local,err:=walkLocal(localDir)
    if err!=nil{return SyncPreview{},err}
    remote,err:=walkRemote(c,remoteDir)
    if err!=nil{return SyncPreview{},err}
    source,target:=local,remote
    if direction=="download" {source,target=remote,local}
    result:=SyncPreview{Direction:direction,LocalDir:localDir,RemoteDir:remoteDir,Actions:[]SyncAction{}}
    keys:=make([]string,0,len(source))
    for key:=range source {keys=append(keys,key)}
    sort.Strings(keys)
    for _,key:=range keys {
        info:=source[key]
        if info.isDir {continue}
        current,exists:=target[key]
        act:=SyncAction{Relative:key,Size:info.size,Operation:"copy",Reason:"missing"}
        localPath:=filepath.Join(localDir,filepath.FromSlash(key))
        remotePath:=path.Join(remoteDir,key)
        act.Source,act.Destination=localPath,remotePath
        if direction=="download" {act.Source,act.Destination=remotePath,localPath}
        if exists {
            if current.isDir {act.Operation="conflict";act.Reason="target is a directory"} else if current.size==info.size && absDuration(current.modified.Sub(info.modified))<2*time.Second {
                act.Operation="skip";act.Reason="unchanged"
            }else if current.modified.After(info.modified.Add(2*time.Second)){
                act.Operation="conflict";act.Reason="destination is newer"
            }else{
                act.Reason="changed"
            }
        }
        if act.Operation=="skip" {result.Skipped++;continue}
        if act.Operation=="copy" {result.Bytes+=act.Size}
        result.Actions=append(result.Actions,act)
    }
    return result,nil
}
func absDuration(d time.Duration) time.Duration {if d<0{return -d};return d}

func walkLocal(root string)(map[string]syncInfo,error){
    result:=map[string]syncInfo{}
    err:=filepath.WalkDir(root,func(name string,ent os.DirEntry,walkErr error)error{
        if walkErr!=nil{return walkErr}
        if name==root{return nil}
        if len(result)>=maxSyncEntries{return apperror.New("sftpAdvancedDirectorySyncExceeds4000Entries",nil)}
        info,err:=ent.Info()
        if err!=nil{return err}
        if info.Mode()&os.ModeSymlink!=0{return nil}
        rel,err:=filepath.Rel(root,name)
        if err!=nil{return err}
        result[filepath.ToSlash(rel)]=syncInfo{isDir:info.IsDir(),size:info.Size(),modified:info.ModTime()}
        return nil
    })
    return result,err
}
func walkRemote(c *pkg.Client,root string)(map[string]syncInfo,error){
    info,err:=c.Lstat(root)
    if err!=nil{return nil,err}
    if !info.IsDir(){return nil,apperror.New("sftpAdvancedRemoteSynchronizationRootIsNotADirectory",nil)}
    result:=map[string]syncInfo{}
    var walk func(string,string)error
    walk=func(folder,prefix string)error{
        entries,err:=c.ReadDir(folder)
        if err!=nil{return err}
        for _,entry:=range entries {
            if len(result)>=maxSyncEntries{return apperror.New("sftpAdvancedDirectorySyncExceeds4000Entries",nil)}
            if entry.Mode()&os.ModeSymlink!=0 {continue}
            rel:=path.Join(prefix,entry.Name())
            result[rel]=syncInfo{isDir:entry.IsDir(),size:entry.Size(),modified:entry.ModTime()}
            if entry.IsDir(){if err=walk(path.Join(folder,entry.Name()),rel);err!=nil{return err}}
        }
        return nil
    }
    if err:=walk(root,"");err!=nil{return nil,err}
    return result,nil
}

func (m *Manager) BatchChmod(ref domain.ConnectionRef, side string, targets []string, mode string) (int,error) {
    if len(targets)==0 || len(targets)>200 {return 0,apperror.New("sftpAdvancedSelect1To200Files",nil)}
    for _,name:=range targets {if err:=protectRoot(side,name);err!=nil{return 0,err}}
    count:=0
    for _,name:=range targets {
        if err:=m.Operate(ref,side,"chmod",name,mode);err!=nil {
            return count,apperror.Wrap("sftpPartialPermissionsChanged",err,map[string]any{"count":count,"file":name})
        }
        count++
    }
    return count,nil
}

func (m *Manager) EnsureDirectory(ref domain.ConnectionRef, side, directory string) error {
    if err:=validate(side,directory);err!=nil{return err}
    if _,err:=m.lookup(ref);err!=nil{return err}
    if side=="local"{return os.MkdirAll(directory,0755)}
    c,release,err:=m.borrowRemote(ref)
    if err!=nil{return err}
    defer release()
    return c.MkdirAll(directory)
}
