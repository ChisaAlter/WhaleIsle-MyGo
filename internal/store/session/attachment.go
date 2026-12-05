package session

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"whaleisle/internal/dsh"
	"whaleisle/internal/dsh/api"
	"whaleisle/internal/paths"
	"whaleisle/internal/rootio"
)

// ErrIsolatedAttachmentCacheUnavailable is returned when isolated desktop mode runs without a bound attachment cache root.
var ErrIsolatedAttachmentCacheUnavailable = errors.New("session: isolated attachment cache root handle unavailable")

const maxAttachmentCacheEntries = 512

var attachmentCache struct {
	mu    sync.Mutex
	dir   string
	root  *os.Root
	paths map[string]string // attachmentId -> local path
	order []string          // oldest -> newest for bounded LRU eviction
}

// SetAttachmentCacheDir installs the directory used for session/attachment blobs.
func SetAttachmentCacheDir(dir string) {
	SetAttachmentCacheRoot(dir, nil)
}

// SetAttachmentCacheRoot installs the cache directory and bound *os.Root handle for attachment writes.
func SetAttachmentCacheRoot(dir string, root *os.Root) {
	attachmentCache.mu.Lock()
	attachmentCache.dir = strings.TrimSpace(dir)
	attachmentCache.root = root
	if attachmentCache.paths == nil {
		attachmentCache.paths = map[string]string{}
	}
	attachmentCache.mu.Unlock()
}

func currentAttachmentCacheTarget() (string, *os.Root, error) {
	attachmentCache.mu.Lock()
	dir := attachmentCache.dir
	root := attachmentCache.root
	attachmentCache.mu.Unlock()
	if root != nil {
		if dir == "" {
			dir = root.Name()
		}
		return dir, root, nil
	}
	if paths.IsolatedDesktopRun() {
		return "", nil, ErrIsolatedAttachmentCacheUnavailable
	}
	if dir == "" {
		dir = filepath.Join(os.TempDir(), "whaleisle-attachments")
	}
	return dir, nil, nil
}

func writeAttachmentBlob(fileName string, raw []byte, perm os.FileMode) (string, error) {
	dir, root, err := currentAttachmentCacheTarget()
	if err != nil {
		return "", err
	}
	if root != nil {
		if err := rootio.WriteFileAtomic(root, fileName, raw, perm); err != nil {
			return "", err
		}
		return filepath.Join(dir, fileName), nil
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	local := filepath.Join(dir, fileName)
	if err := os.WriteFile(local, raw, perm); err != nil {
		return "", err
	}
	return local, nil
}

// CachedAttachmentPath returns a previously fetched local path for attachmentId.
func CachedAttachmentPath(attachmentID string) string {
	if attachmentID == "" {
		return ""
	}
	attachmentCache.mu.Lock()
	defer attachmentCache.mu.Unlock()
	return attachmentCache.paths[attachmentID]
}

// FetchAttachment calls session/attachment with the exact provider-owned ID and
// writes decoded bytes to the cache dir. Whitespace is part of an opaque ID.
func (s *Store) FetchAttachment(ctx context.Context, attachmentID string) (string, error) {
	if attachmentID == "" {
		return "", os.ErrInvalid
	}
	s.mu.Lock()
	binding, sessionID := s.planHistoryBinding, s.selectedID
	s.mu.Unlock()
	read := s.CaptureAttachmentRead(binding, sessionID)
	if read.Fetch == nil {
		return "", ErrNoClient
	}
	return read.Fetch(ctx, attachmentID)
}

// imageAttachmentRef scans durable message rows for the image content block
// carrying attachmentID and returns its full provider-owned reference. The
// Host verifies media type, byte length and dimensions against the stored
// bytes, so an id-only request fails boundary validation; the reference is
// only complete inside the projected journal content.
func imageAttachmentRef(messages []Message, attachmentID string) map[string]any {
	for i := range messages {
		raw := messages[i].Raw
		if len(raw) == 0 {
			continue
		}
		var ev struct {
			Data struct {
				Content []json.RawMessage `json:"content"`
				Message struct {
					Content []json.RawMessage `json:"content"`
				} `json:"message"`
			} `json:"data"`
		}
		if err := json.Unmarshal(raw, &ev); err != nil {
			continue
		}
		blocks := ev.Data.Content
		if len(blocks) == 0 {
			blocks = ev.Data.Message.Content
		}
		for _, block := range blocks {
			var blk struct {
				Type       string          `json:"type"`
				Attachment json.RawMessage `json:"attachment"`
			}
			if err := json.Unmarshal(block, &blk); err != nil || blk.Type != "image" || len(blk.Attachment) == 0 {
				continue
			}
			var ref map[string]any
			if err := json.Unmarshal(blk.Attachment, &ref); err != nil {
				continue
			}
			if id, _ := ref["attachmentId"].(string); id == attachmentID {
				return ref
			}
		}
	}
	return nil
}

// fetchSessionAttachment shares decoding and storage while callers choose the cache namespace.
func fetchSessionAttachment(ctx context.Context, client *dsh.Client, sessionID, attachmentID, identity string, ref map[string]any) (string, error) {
	var out api.SessionAttachmentValue
	attachment := map[string]any{"attachmentId": attachmentID}
	for k, v := range ref {
		attachment[k] = v
	}
	err := client.Call(ctx, "session/attachment", map[string]any{
		"request": map[string]any{
			"sessionId":  sessionID,
			"attachment": attachment,
		},
	}, &out)
	if err != nil {
		return "", err
	}
	raw, err := decodeAttachmentData(out.Data)
	if err != nil {
		return "", err
	}
	ext := ".bin"
	if mt := strings.ToLower(out.Attachment.MediaType); strings.Contains(mt, "png") {
		ext = ".png"
	} else if strings.Contains(mt, "jpeg") || strings.Contains(mt, "jpg") {
		ext = ".jpg"
	} else if strings.Contains(mt, "gif") {
		ext = ".gif"
	} else if strings.Contains(mt, "webp") {
		ext = ".webp"
	} else if name := out.Attachment.Name; name != nil && filepath.Ext(*name) != "" {
		ext = filepath.Ext(*name)
	}
	// IDs are provider-owned and opaque; never interpret them as local paths.
	cacheKey := sha256.Sum256([]byte(sessionID + "\x00" + identity))
	local, err := writeAttachmentBlob(fmt.Sprintf("%x", cacheKey)+ext, raw, 0o644)
	if err != nil {
		return "", err
	}
	attachmentCache.mu.Lock()
	if attachmentCache.paths == nil {
		attachmentCache.paths = map[string]string{}
	}
	putAttachmentCacheLocked(identity, local)
	attachmentCache.mu.Unlock()
	return local, nil
}

func putAttachmentCacheLocked(identity, local string) {
	if _, exists := attachmentCache.paths[identity]; exists {
		removeAttachmentOrderLocked(identity)
	}
	attachmentCache.paths[identity] = local
	attachmentCache.order = append(attachmentCache.order, identity)
	for len(attachmentCache.order) > maxAttachmentCacheEntries {
		evict := attachmentCache.order[0]
		attachmentCache.order = attachmentCache.order[1:]
		delete(attachmentCache.paths, evict)
	}
}

func removeAttachmentOrderLocked(identity string) {
	for i, id := range attachmentCache.order {
		if id == identity {
			attachmentCache.order = append(attachmentCache.order[:i], attachmentCache.order[i+1:]...)
			return
		}
	}
}

func decodeAttachmentData(data string) ([]byte, error) {
	data = strings.TrimSpace(data)
	if data == "" {
		return nil, os.ErrInvalid
	}
	if i := strings.Index(data, ","); strings.HasPrefix(data, "data:") && i > 0 {
		data = data[i+1:]
	}
	return base64.StdEncoding.DecodeString(data)
}

// ForgetCachedAttachment allows an explicit retry after missing/corrupt cache
// content. The next read still goes through the session-authorized endpoint.
func ForgetCachedAttachment(attachmentID string) {
	attachmentCache.mu.Lock()
	delete(attachmentCache.paths, attachmentID)
	removeAttachmentOrderLocked(attachmentID)
	attachmentCache.mu.Unlock()
}
