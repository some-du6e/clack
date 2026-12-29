// SPDX-License-Identifier: Unlicense OR MIT

package gpu

import (
	"image"

	"gioui.org/gpu/internal/driver"
)

// Clack patch 77 (CLACK_PATCHES.md §77): a frame of the last frame's very ops
// draws from what that frame worked out of them. Only its live images (patch
// 35) can look different.

// ClackAgain is a GPU that can be told so.
type ClackAgain interface {
	// ClackSameOps says the next Frame's ops are the last one's, unchanged.
	ClackSameOps()
}

const (
	// how many textures, and of how many bytes, such frames may make before
	// the ops are read again: only that lets go of the ones no longer shown
	againTextures = 64
	againTexBytes = 8 << 20
)

// liveOp is an op drawing a live image, and its place in the signatures.
type liveOp struct{ op, sig int }

// liveNow is a live op's texture in the frame in progress.
type liveNow struct {
	liveOp
	tex driver.Texture
	id  uint64
}

// layerOp is an op a layer's composite takes the place of (drawLayers).
type layerOp struct {
	at int
	op imageOp
}

func (g *gpu) ClackSameOps() { g.sameOps = true }

// noteLive notes op i, about to get signature sig, if its image is live.
func (p *partialFrames) noteLive(m *material, i, sig int) {
	if m.material != materialTexture {
		return
	}
	switch m.data.handle.(type) {
	case externalImage:
		p.external = true // its owner counts on frames letting go of it
	case liveImage:
		p.live = append(p.live, liveOp{i, sig})
	}
}

func (g *gpu) keepLayerOps() {
	p, ops := &g.partial, g.drawOps.imageOps
	p.layerOps = p.layerOps[:0]
	for _, l := range g.drawOps.layers {
		if l.opStart < l.opEnd && l.opEnd <= len(ops) {
			p.layerOps = append(p.layerOps, layerOp{l.opStart, ops[l.opStart]})
		}
	}
}

func (g *gpu) restoreLayerOps() {
	p := &g.partial
	for i := range p.layerOps {
		g.drawOps.imageOps[p.layerOps[i].at] = p.layerOps[i].op
		p.layerOps[i] = layerOp{}
	}
	p.layerOps = p.layerOps[:0]
}

// canAgain reports whether a frame of the last one's ops into target can be
// drawn from what is left of it.
func (g *gpu) canAgain(target RenderTarget, viewport image.Point) bool {
	p := &g.partial
	mode := partialMode{textures: clackPartial.textures.Load(), frameTex: clackPartial.frameTex.Load()}
	if !p.again || !p.valid || !g.drawOps.clear || !p.haveSigs || p.viewport != viewport || p.mode != mode || p.epoch != clackPartial.epoch.Load() ||
		clackPartial.off.Load() || clackPartial.whole.Load() || g.cache.nextID-p.againFrom > againTextures || p.againBytes > againTexBytes {
		return false
	}
	if _, isTex := target.(driver.Texture); isTex && !mode.frameTex {
		return p.key == any(target)
	}
	return p.key == any(frameTexKey{}) && p.frameTex != nil && p.frameSize == viewport
}

// drawAgain draws the frame into defFBO: its live images that moved on, in
// their rectangles. It reports false, with nothing drawn, when the ops have to
// be read after all: too much changed, or a path there was never uploaded.
func (g *gpu) drawAgain(defFBO driver.Texture, target RenderTarget, viewport image.Point) bool {
	p, r, d := &g.partial, g.renderer, &g.drawOps
	var set rectSet
	p.now = p.now[:0]
	for _, l := range p.live {
		m := &d.imageOps[l.op].material
		had := g.cache.nextID
		t, id := r.texHandle(g.cache, m.data)
		if g.cache.nextID != had {
			sz := m.data.src.Bounds().Size()
			p.againBytes += int64(sz.X*sz.Y) * 4
		}
		if id != m.texID {
			p.now = append(p.now, liveNow{l, t, id})
			set.add(d.imageOps[l.op].clip)
		}
	}
	if r.stats.Externals > 0 { // a live image that became an external one
		return false
	}
	vp := image.Rectangle{Max: viewport}
	dmg := make([]image.Rectangle, 0, len(set.r))
	var px int64
	for _, c := range set.r {
		if c = c.Intersect(vp); !c.Empty() {
			dmg = append(dmg, c)
			px += area(c)
		}
	}
	if px*1024 > area(vp)*partialMaxArea {
		return false
	}
	for _, po := range d.pathOps {
		if po.inDamage(dmg) {
			if v, ok := d.pathCache.get(po.pathKey); !ok || v.data.data == nil {
				return false
			}
		}
	}
	col := d.clearColor
	d.clearColor = p.color // the ops' own, if they filled the window
	if len(dmg) > 0 && !g.clearTexture(dmg) {
		d.clearColor = col
		return false
	}
	for _, n := range p.now {
		m := &d.imageOps[n.op].material
		m.tex, m.texID = n.tex, n.id
		// the next frame that reads its ops finds this one changed, even if
		// the image is back where it was when they were read last
		p.poison++
		p.sigs[n.sig].h = [2]uint64{^uint64(0), p.poison}
	}
	out := partialTarget{pass: p.frameTex, tex: p.frameTex, copy: true}
	if t, ok := p.key.(driver.Texture); ok {
		out = partialTarget{pass: defFBO, tex: t}
	}
	st := &r.stats
	st.Partial, st.Again, st.DamageRects, st.DamagePx = true, true, len(dmg), px
	r.stencilClips(d.pathCache, d.pathOps, dmg)
	r.prepareIntersections(d.imageOps)
	r.intersect(d.imageOps, dmg)
	r.prepareDrawOps(d.imageOps)
	g.keepLayerOps()
	r.drawLayers(d.layers, d.imageOps, dmg)
	g.partialClear(out, dmg, viewport)
	if len(dmg) > 0 {
		st.Passes++
		g.ctx.BeginRenderPass(out.pass, driver.LoadDesc{Action: driver.LoadActionKeep, ClearColor: d.clearColor})
		g.ctx.Viewport(0, 0, viewport.X, viewport.Y)
		r.drawOps(false, image.Point{}, viewport, d.imageOps, r.mainRects(dmg, viewport))
		g.ctx.EndRenderPass()
	}
	g.partialEnd(defFBO, out, viewport)
	g.restoreLayerOps()
	d.clear = false
	p.lastWhole, p.lastSmall = false, true
	st.DeviceTextureBytes, st.DeviceBufferBytes = -1, -1
	if rd, ok := g.ctx.(driver.ClackResources); ok {
		st.DeviceTextureBytes, st.DeviceBufferBytes = rd.ClackResourceBytes()
	}
	st.FrameTextureBytes = p.heldBytes()
	return true
}
