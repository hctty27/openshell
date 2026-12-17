package sftp

import (
    "context"
    "errors"
    "fmt"
    "os"
    "path"
    "path/filepath"
    "sort"
    "strconv"
    "strings"
    "sync"

    "github.com/hctty27/openshell/internal/apperror"
    "github.com/hctty27/openshell/internal/domain"
    pkg "github.com/pkg/sftp"
    "golang.org/x/crypto/ssh"
)

type Entry struct {
    Name string `json:"name"`
    Path string `json:"path"`
    IsDir bool `json:"isDir"`
    IsSymlink bool `json:"isSymlink"`
    // TargetIsDir is set for symbolic links that resolve to a directory so
    // the browser can open them like folders.
    TargetIsDir bool `json:"targetIsDir,omitempty"`
    // LinkBroken is set for symbolic links whose target cannot be resolved.
    LinkBroken bool `json:"linkBroken,omitempty"`
    Size int64 `json:"size"`
    Modified int64 `json:"modified"`
    Mode string `json:"mode"`
}
type Paths struct {
    Local string `json:"local"`
    Remote string `json:"remote"`
}
type Lookup func(domain.ConnectionRef) (*ssh.Client, error)

type Manager struct {
    lookup Lookup
    emit func(string, any)
    mu sync.Mutex
    tasks map[string]*job
    slots map[string]chan struct{}
    slotUsers map[string]int
    workers sync.WaitGroup
    globalSlots chan struct{}
    maxConcurrent int
    reserved map[string]struct{}
    closed bool
    poolMu sync.Mutex
    pool map[domain.ConnectionRef]*cachedRemote
    poolEpoch map[string]uint64
    poolClosed bool
}

func NewManager(lookup Lookup, emit func(string, any)) *Manager {
    return &Manager{lookup: lookup, emit: emit, tasks: make(map[string]*job), slots: make(map[string]chan struct{}), slotUsers: make(map[string]int), globalSlots: make(chan struct{}, 6), maxConcurrent: 3, reserved: make(map[string]struct{}), pool: make(map[domain.ConnectionRef]*cachedRemote), poolEpoch: make(map[string]uint64)}
}

// The limit is global to OpenShell and applies to newly created per-connection
// task queues; active queues keep their original capacity until drained.
func (m *Manager) Concurrency() int {
    m.mu.Lock()
    defer m.mu.Unlock()
    return m.maxConcurrent
}

func (m *Manager) SetConcurrency(value int) error {
    switch value {
    case 1, 2, 3, 4, 6:
    default:
        return apperror.New("sftpInvalidConcurrentTransferLimit", nil)
    }
    m.mu.Lock()
    m.maxConcurrent = value
    m.mu.Unlock()
    return nil
}

func (m *Manager) remote(ref domain.ConnectionRef) (*pkg.Client, error) {
    transport, err := m.lookup(ref)
    if err != nil { return nil, err }
    return pkg.NewClient(transport)
}

func validate(side, name string) error {
    if strings.IndexByte(name, 0) >= 0 { return apperror.New("sftpFileInvalidFilePath",nil) }
    switch side {
    case "local":
        if !filepath.IsAbs(name) { return apperror.New("sftpFileLocalPathMustBeAbsolute",nil) }
    case "remote":
        if !path.IsAbs(name) { return apperror.New("sftpFileRemotePathMustBeAbsolute",nil) }
    default:
        return apperror.New("sftpFileInvalidFileLocation",nil)
    }
    return nil
}
func protectRoot(side, name string) error {
    if err := validate(side, name); err != nil { return err }
    if side == "remote" && path.Clean(name) == "/" { return apperror.New("sftpFileRootDirectoryCannotBeModified",nil) }
    if side == "local" && filepath.Dir(filepath.Clean(name)) == filepath.Clean(name) {
        return apperror.New("sftpFileVolumeRootCannotBeModified",nil)
    }
    return nil
}
func makeEntry(dir string, info os.FileInfo, remote bool) Entry {
    name := filepath.Join(dir, info.Name())
    if remote { name = path.Join(dir, info.Name()) }
    return Entry{
        Name: info.Name(), Path: name, IsDir: info.IsDir(),
        IsSymlink: info.Mode()&os.ModeSymlink != 0,
        Size: info.Size(), Modified: info.ModTime().UnixMilli(),
        Mode: fmt.Sprintf("%04o", info.Mode().Perm()),
    }
}
func (m *Manager) Homes(ref domain.ConnectionRef) (Paths, error) {
    home, err := os.UserHomeDir()
    if err != nil { return Paths{}, err }
    c, release, err := m.borrowRemote(ref)
    if err != nil { return Paths{}, err }
    defer release()
    remoteHome, err := c.Getwd()
    if err != nil { return Paths{}, err }
    return Paths{Local: home, Remote: remoteHome}, nil
}
func (m *Manager) List(ref domain.ConnectionRef, side, directory string) ([]Entry, error) {
    return m.ListContext(context.Background(), ref, side, directory)
}

func (m *Manager) ListContext(ctx context.Context, ref domain.ConnectionRef, side, directory string) ([]Entry, error) {
    if err := ctx.Err(); err != nil { return nil, err }
    if err := validate(side, directory); err != nil { return nil, err }
    if _, err := m.lookup(ref); err != nil { return nil, err }
    var infos []os.FileInfo
    if side == "local" {
        entries, err := os.ReadDir(directory)
        if err != nil { return nil, err }
        infos = make([]os.FileInfo, 0, len(entries))
        for _, ent := range entries {
            if err := ctx.Err(); err != nil { return nil, err }
            info, err := ent.Info()
            if err != nil { return nil, err }
            infos = append(infos, info)
        }
    } else {
        c, release, err := m.borrowRemote(ref)
        if err != nil { return nil, err }
        defer release()
        if err := ctx.Err(); err != nil { return nil, err }
        infos, err = c.ReadDirContext(ctx, directory)
        if err != nil { return nil, err }
        out := make([]Entry, 0, len(infos))
        resolved := 0
        for _, info := range infos {
            if err := ctx.Err(); err != nil { return nil, err }
            entry := makeEntry(directory, info, true)
            if entry.IsSymlink && resolved < maxResolvedSymlinks {
                resolved++
                target, statErr := c.Stat(entry.Path)
                resolveLink(&entry, target, statErr)
            }
            out = append(out, entry)
        }
        sortEntries(out)
        return out, nil
    }
    out := make([]Entry, 0, len(infos))
    resolved := 0
    for _, info := range infos {
        if err := ctx.Err(); err != nil { return nil, err }
        entry := makeEntry(directory, info, false)
        if entry.IsSymlink && resolved < maxResolvedSymlinks {
            resolved++
            target, statErr := os.Stat(entry.Path)
            resolveLink(&entry, target, statErr)
        }
        out = append(out, entry)
    }
    sortEntries(out)
    return out, nil
}

// resolveLink shows a symbolic link with its target's size, permissions and
// time (the link's own 7 B / 0777 means nothing to the user), or marks it
// broken when the target cannot be reached.
func resolveLink(entry *Entry, target os.FileInfo, err error) {
    if err != nil || target == nil {
        entry.LinkBroken = true
        return
    }
    entry.TargetIsDir = target.IsDir()
    entry.Size = target.Size()
    entry.Modified = target.ModTime().UnixMilli()
    entry.Mode = fmt.Sprintf("%04o", target.Mode().Perm())
}

// maxResolvedSymlinks bounds extra stat round trips in huge directories.
const maxResolvedSymlinks = 256

func sortEntries(out []Entry) {
    isDir := func(e Entry) bool { return e.IsDir || e.TargetIsDir }
    sort.Slice(out, func(i,j int) bool {
        if isDir(out[i]) != isDir(out[j]) { return isDir(out[i]) }
        return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name)
    })
}

func checkNotExists(check func(string) (os.FileInfo, error), target string) error {
    _, err := check(target)
    if err == nil { return os.ErrExist }
    if errors.Is(err, os.ErrNotExist) { return nil }
    return err
}
func (m *Manager) Operate(ref domain.ConnectionRef, side, operation, source, argument string) error {
    if err := validate(side, source); err != nil { return err }
    if _, err := m.lookup(ref); err != nil { return err }
    if operation == "delete" || operation == "rename" {
        if err := protectRoot(side, source); err != nil { return err }
    }
    if operation == "rename" {
        if err := protectRoot(side, argument); err != nil { return err }
        if source == argument { return apperror.New("sftpFileSourceAndTargetAreIdentical",nil) }
    }
    var perms os.FileMode
    if operation == "chmod" {
        n, err := strconv.ParseUint(argument, 8, 16)
        if err != nil || n > 0777 { return apperror.New("sftpFileInvalidOctalFilePermission",nil) }
        perms = os.FileMode(n)
    }
    if side == "local" {
        switch operation {
        case "mkdir": return os.Mkdir(source, 0755)
        case "rename":
            if err := checkNotExists(os.Lstat, argument); err != nil { return err }
            return os.Rename(source, argument)
        case "delete": return os.RemoveAll(source)
        case "chmod": return os.Chmod(source, perms)
        default: return apperror.New("sftpFileUnsupportedFileOperation",nil)
        }
    }
    c, release, err := m.borrowRemote(ref)
    if err != nil { return err }
    defer release()
    switch operation {
    case "mkdir": return c.Mkdir(source)
    case "rename":
        if err := checkNotExists(c.Lstat, argument); err != nil { return err }
        return c.Rename(source, argument)
    case "delete":
        info, err := c.Lstat(source)
        if err != nil { return err }
        if info.Mode()&os.ModeSymlink != 0 { return c.Remove(source) }
        return c.RemoveAll(source)
    case "chmod": return c.Chmod(source, perms)
    default: return apperror.New("sftpFileUnsupportedFileOperation",nil)
    }
}
