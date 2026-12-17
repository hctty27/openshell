package sftp

import (
	"context"
	"errors"
	"io"
	"os"
	"path"
	"strings"
	"unicode/utf8"

	"github.com/hctty27/openshell/internal/domain"
)

const (
	aiSearchEntries = 1000
	aiSearchDirectories = 80
	aiSearchDepth = 8
	aiSearchMatches = 50
	aiSearchFileBytes = 256 * 1024
	aiSearchTotalBytes = 4 * 1024 * 1024
)

type AISearchMatch struct {
	Path string `json:"path"`
	Line int `json:"line,omitempty"`
	Preview string `json:"preview,omitempty"`
}

type AISearchResult struct {
	Matches []AISearchMatch `json:"matches"`
	Scanned int `json:"scanned_entries"`
	BytesRead int64 `json:"bytes_read"`
	Skipped int `json:"skipped_entries"`
	Limited bool `json:"limited"`
}

// AISearch uses a dedicated SFTP subsystem, so cancellation does not close the
// browser's pooled SFTP client. No shell commands or regexes are executed.
// permitted must reject sensitive paths before directory traversal or file reads.
func (m *Manager) AISearch(ctx context.Context, ref domain.ConnectionRef, root, query string, content bool, permitted func(string) bool) (AISearchResult, error) {
	result := AISearchResult{Matches: []AISearchMatch{}}
	if err := validate("remote", root); err != nil { return result, err }
	if root == "/" || path.Clean(root) != root || permitted == nil || !permitted(root) {
		return result, errors.New("search requires a direct, non-sensitive project directory, not the filesystem root")
	}
	if len(query) == 0 || len(query) > 256 || !utf8.ValidString(query) || strings.ContainsAny(query, "\x00\r\n") {
		return result, errors.New("search query must be 1-256 bytes of single-line text")
	}
	if err := ctx.Err(); err != nil { return result, err }
	c, err := m.remote(ref)
	if err != nil { return result, err }
	defer c.Close()
	stop := context.AfterFunc(ctx, func() { _ = c.Close() })
	defer stop()

	type folder struct { name string; depth int }
	queue := []folder{{root,0}}
	dirs := 0
	for len(queue) > 0 {
		if err := ctx.Err(); err != nil { return result, err }
		if dirs >= aiSearchDirectories || result.Scanned >= aiSearchEntries || len(result.Matches) >= aiSearchMatches {
			result.Limited = true
			break
		}
		f := queue[0]; queue = queue[1:]
		// Reject changed or linked directories instead of following them.
		info, statErr := c.Lstat(f.name)
		if statErr != nil || !info.IsDir() || !permitted(f.name) {
			if f.depth == 0 { return result, errors.New("search root is not an accessible directory") }
			result.Skipped++
			continue
		}
		if f.depth == 0 {
			canonical, realErr := c.RealPath(f.name)
			if realErr != nil || canonical != f.name {
				return result, errors.New("search root changed or cannot be verified")
			}
		}
		dirs++
		entries, readErr := c.ReadDirContext(ctx,f.name)
		if readErr != nil {
			if ctx.Err() != nil { return result, ctx.Err() }
			if f.depth == 0 { return result, readErr }
			result.Skipped++
			continue
		}
		for _, entry := range entries {
			if err := ctx.Err(); err != nil { return result, err }
			if result.Scanned >= aiSearchEntries || len(result.Matches) >= aiSearchMatches {
				result.Limited = true
				break
			}
			result.Scanned++
			name := entry.Name()
			if name == "." || name == ".." || name == "" || strings.ContainsAny(name,"/\x00") {
				result.Skipped++; continue
			}
			full := path.Join(f.name,name)
			if !permitted(full) || entry.Mode() & os.ModeSymlink != 0 {
				result.Skipped++; continue
			}
			if entry.IsDir() {
				if f.depth < aiSearchDepth && len(queue) < aiSearchDirectories {
					queue = append(queue, folder{full,f.depth+1})
				} else { result.Limited = true }
			}
			if !content {
				if strings.Contains(strings.ToLower(name),strings.ToLower(query)) {
					result.Matches = append(result.Matches,AISearchMatch{Path:full})
				}
				continue
			}
			if !entry.Mode().IsRegular() || entry.Size() > aiSearchFileBytes {
				if !entry.IsDir() { result.Skipped++ }
				continue
			}
			if result.BytesRead + int64(aiSearchFileBytes+1) > aiSearchTotalBytes {
				result.Limited = true
				return result,nil
			}
			// Recheck regularity immediately before opening; parent dir is verified canonical.
			current,e := c.Lstat(full)
			if e != nil || !current.Mode().IsRegular() || current.Size() > aiSearchFileBytes {
				result.Skipped++; continue
			}
			file,e := c.Open(full)
			if e != nil { result.Skipped++; continue }
			var raw []byte
			if current.Size() <= 32*1024 {
				buf := make([]byte, int(current.Size())+1)
				n, readErr := file.ReadAt(buf, 0)
				if readErr != nil && readErr != io.EOF {
					e = readErr
				} else if n == len(buf) {
					raw, e = io.ReadAll(io.LimitReader(documentReader{ctx: ctx, source: file}, aiSearchFileBytes+1))
				} else {
					raw = buf[:n]
				}
			} else {
				raw, e = io.ReadAll(io.LimitReader(documentReader{ctx: ctx, source: file}, aiSearchFileBytes+1))
			}
			_ = file.Close()
			result.BytesRead += int64(len(raw))
			if ctx.Err() != nil { return result,ctx.Err() }
			if e != nil || len(raw)>aiSearchFileBytes || !utf8.Valid(raw) || strings.IndexByte(string(raw),0)>=0 {
				result.Skipped++; continue
			}
			for i,line := range strings.Split(string(raw),"\n") {
				if !strings.Contains(line,query) { continue }
				preview := []rune(strings.TrimSuffix(line,"\r"))
				if len(preview)>240 { preview=preview[:240] }
				result.Matches=append(result.Matches,AISearchMatch{Path:full,Line:i+1,Preview:string(preview)})
				if len(result.Matches)>=aiSearchMatches { result.Limited=true;break }
			}
		}
	}
	return result,ctx.Err()
}
