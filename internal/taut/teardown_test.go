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
