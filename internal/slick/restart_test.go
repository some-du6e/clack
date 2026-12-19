package slick

import (
	"testing"
)

// A delayed start may settle after a disable and re-enable. The first
// instance must stop exactly once, and its replacement must remain stoppable.
func TestLateStartDoesNotStopReplacement(t *testing.T) {
	h := newHarness(t)
	var got []string
	h.jsInto(`
 const results = []
 for (const host of [T, S]) {
   for (const fail of [false, true]) {
     const id = 'LateStart'
     const code = "class extends Base { static id = 'LateStart'; static defaultConfig = {enabled:false}; start(){ return globalThis.onLateStart(this) } stop(){ globalThis.onLateStop(this) } }"
     if (host === T) T.load(code.replace('extends Base', 'extends globalThis.TautPlugin'))
     else S.load("globalThis.__slickPlugins.push(require => { const Base = require('$slick').SlickPlugin; return " + code + " })")
     let release, entered
     const started = new Promise(resolve => entered = resolve)
     const gate = new Promise(resolve => release = resolve)
     let first
     globalThis.onLateStart = async instance => {
       if (first) return
       first = instance
       entered()
       await gate
       if (fail) throw Error('late failure')
     }
     globalThis.onLateStop = instance => results.push(instance === first ? 'first' : 'second')
     const pending = host.start(id, {})
     await Promise.race([started, pending.then(err => { throw Error(err || 'missing start') })])
     await host.stop(id)
     const err = await host.start(id, {})
     if (err) throw Error(err)
     release()
     await pending
     results.push('settled')
     await host.unload(id)
     delete globalThis.onLateStart
     delete globalThis.onLateStop
   }
 }
 return results`, &got)
	if len(got) != 12 {
		t.Fatalf("unexpected lifecycle events %v", got)
	}
	for i, event := range got {
		if event != []string{"first", "settled", "second"}[i%3] {
			t.Fatalf("unexpected lifecycle events %v", got)
		}
	}
}

func TestLateStopKeepsSlickReplacement(t *testing.T) {
	h := newHarness(t)
	var got int
	h.jsInto(`
 const id = 'LateStop'
 let count = 0
 const load = () => S.load("globalThis.__slickPlugins.push(require => { const Base = require('$slick').SlickPlugin; return class extends Base {static id='LateStop'; static defaultConfig={enabled:false}; start(){globalThis.onStartLate()} stop(){return globalThis.onStopLate()} } })")
 for (const reload of [false,true]) {
   for (const unload of [false,true]) {
     let release
     const gate = new Promise(resolve => release = resolve)
     let starts = 0, stops = 0
     globalThis.onStartLate = () => starts++
     globalThis.onStopLate = () => ++stops === 1 ? gate : null
     const start = async () => { const err = await S.start(id, {}); if (err) throw Error(err) }
     load()
     await start()
     const pending = unload ? S.unload(id) : start()
     if (reload) load()
     await start()
     release()
     await pending
     await S.unload(id)
     if (starts !== 2 || stops !== 2) throw Error('unexpected lifecycle ' + starts + '/' + stops)
     count++
   }
 }
 delete globalThis.onStartLate
 delete globalThis.onStopLate
 return count`, &got)
	if got != 4 {
		t.Fatalf("completed %d replacement cases", got)
	}
}
