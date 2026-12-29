package imgcache

import (
	"container/list"
	"time"
)

// PartImages are the images one part of a frame drew, or waits for: what
// FrameBegin and FrameRedrawn keep for a whole frame, for a pane that is
// drawn again from its last ops while the rest is laid out (ui's kept
// panes).
type PartImages struct {
	els   []*list.Element
	loads []key
}

// BeginPart records the Gets from now to EndPart into p. One at a time.
func (c *Cache) BeginPart(p *PartImages) {
	clear(p.els)
	clear(p.loads)
	p.els, p.loads = p.els[:0], p.loads[:0]
	if c == nil {
		return
	}
	c.mu.Lock()
	c.part = p
	c.mu.Unlock()
}

// EndPart ends BeginPart's part.
func (c *Cache) EndPart() {
	if c == nil {
		return
	}
	c.mu.Lock()
	c.part = nil
	c.mu.Unlock()
}

// PartRedrawn says p's part was drawn again from its ops, with no Get: its
// images count as this frame's.
func (c *Cache) PartRedrawn(p *PartImages) {
	if c == nil {
		return
	}
	now := time.Now().UnixMilli()
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, el := range p.els {
		e := el.Value.(*entry)
		if c.entries[e.k] != el { // gone since; its op still draws
			continue
		}
		e.used = now
		c.lru.MoveToFront(el)
		if e.gen != c.gen {
			e.gen = c.gen
			c.genEls = append(c.genEls, el)
		}
	}
	for _, k := range p.loads {
		if w, ok := c.waiting[k]; ok {
			w.asked = now
			if w.gen != c.gen {
				w.gen = c.gen
				c.genLoads = append(c.genLoads, k)
			}
			c.waiting[k] = w
		}
	}
	c.drawnAt = now
}
