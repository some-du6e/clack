package imgcache

import (
	"context"
	"errors"
)

// Bytes is url's encoded image as the cache loads it (the disk tier, else a
// fetch that fills it), for a use outside Gio: a notification's inline
// emoji. Only bytes with an image header are returned. It gives up when ctx
// ends; the load then finishes by itself and still fills the disk tier.
func (c *Cache) Bytes(ctx context.Context, url string) ([]byte, error) {
	if c == nil || url == "" {
		return nil, errors.New("imgcache: nothing to load")
	}
	type result struct {
		data []byte
		err  error
	}
	done := make(chan result, 1)
	go func() {
		data, save, err := c.raw(url)
		if err == nil {
			if _, _, cerr := decodeConfig(data); cerr != nil {
				data, err = nil, undecodable(cerr)
			} else {
				save()
			}
		}
		done <- result{data, err}
	}()
	select {
	case r := <-done:
		return r.data, r.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}
