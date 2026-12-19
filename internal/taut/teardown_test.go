package taut

import "testing"

func TestStopReleasesWithinAndStyles(t *testing.T) {
	h := newHarness(t)
	var got struct {
		Kept, Removed, Settled, Restarted bool
	}
	h.jsInto(`
		T.load("class extends globalThis.TautPlugin { static id = 'Teardown'; static defaultConfig = {enabled:false}; start(){ globalThis.teardownAPI = this.api } }")
		const err = await T.start('Teardown', {})
		if (err) throw Error(err)
		const a = globalThis.teardownAPI
		const old = a.setStyle('body{}', 'theme')
		a.setStyle('body{}', 'theme')
		old()
		const present = () => T.introspect().styles.includes('plugin:Teardown:theme')
		const kept = present()
		let settled = false, restarted = false
		a.within(() => new Promise(() => {}), 60000).then(() => settled = true)
		await T.stop('Teardown')
		await a.within(() => { restarted = true }, 100)
		return {kept, removed: !present(), settled, restarted}
	`, &got)
	if !got.Kept || !got.Removed || !got.Settled || got.Restarted {
		t.Fatalf("teardown state %+v", got)
	}
}

func TestLateStopKeepsReplacement(t *testing.T) {
	h := newHarness(t)
	var count int
	h.jsInto(`
		const id = 'LateStop'
		let count = 0
		for (const reload of [false, true]) {
			for (const unload of [false, true]) {
				let release
				const gate = new Promise(resolve => release = resolve)
				let starts = 0, stops = 0
				const load = () => T.loadFn(() => class extends globalThis.TautPlugin {
					static id = 'LateStop'
					static defaultConfig = {enabled:false}
					start() { starts++ }
					stop() { if (++stops === 1) return gate }
				})
				load()
				const start = async () => {
					const err = await T.start(id, {})
					if (err) throw Error(err)
				}
				await start()
				const pending = unload ? T.unload(id) : start()
				if (reload) load()
				await start()
				release()
				await pending
				if (!T.running().includes(id)) throw Error('replacement missing')
				await T.unload(id)
				if (starts !== 2 || stops !== 2) throw Error('unexpected lifecycle ' + starts + '/' + stops)
				count++
			}
		}
		return count
	`, &count)
	if count != 4 {
		t.Fatalf("completed %d replacement cases", count)
	}
}
