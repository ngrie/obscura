package media

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/ngrie/obscura/internal/catalog"
)

const renderTimeout = time.Minute

// RenderThumbnail returns the frame a player shows at the given position of a
// stored video, as a cleartext JPEG. Positions beyond the end yield the last
// frame. dek must stay valid until the call returns.
func (m *Manager) RenderThumbnail(ctx context.Context, path string, dek []byte, it catalog.Item, at time.Duration) ([]byte, error) {
	if it.Kind != catalog.KindVideo || at < 0 {
		return nil, fmt.Errorf("%w: thumbnail position", ErrInvalid)
	}
	ctx, cancel := context.WithTimeout(ctx, renderTimeout)
	defer cancel()
	// Besides limiting the load, this keeps calls for the same item from
	// replacing each other's loopback registration.
	select {
	case m.renderSem <- struct{}{}:
		defer func() { <-m.renderSem }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	workDir := filepath.Join(m.cfg.WorkDir, catalog.NewID())
	if err := os.Mkdir(workDir, 0o700); err != nil {
		return nil, fmt.Errorf("media: create work dir: %w", err)
	}
	defer func() { _ = os.RemoveAll(workDir) }()

	in := input{url: m.lb.register(it.ID, path, dek), protocols: "http,tcp", format: "mov"}
	defer m.lb.revoke(it.ID)
	at = min(at, time.Duration(it.DurationSec*float64(time.Second)))
	return m.tools.thumbnail(ctx, workDir, in, at)
}
