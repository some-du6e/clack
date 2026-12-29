package slackc

import (
	"reflect"
	"strings"
	"sync"
)

// ProbeTree (a throwaway probe) hears each tree JS delivers, and whether it
// draws just what Go would have drawn without it.
var ProbeTree func(name string, same bool)

var probeSent sync.Map // root → the props last sent, as JSON

// probeSame: the tree is the component's own native alone, given the props Go
// sent; its slots as they were.
func probeSame(in *inst, nodes []*Node) bool {
	if len(nodes) != 1 || nodes[0].T != "@" || nodes[0].N != in.name {
		return false
	}
	var plain func(ns []*Node) bool
	plain = func(ns []*Node) bool {
		for _, n := range ns {
			if _, slot := n.P["$slot"]; n.T != "@" || !slot || !plain(n.C) {
				return false
			}
		}
		return true
	}
	if !plain(nodes[0].C) {
		return false
	}
	b, ok := probeSent.Load(in.root)
	if !ok {
		return false
	}
	sent, err := DecodeProps(b.([]byte))
	if err != nil {
		return false
	}
	for k, v := range sent {
		if k == "children" || strings.Contains(string(encodeArgs([]any{v})), "$slot") {
			continue
		}
		if !reflect.DeepEqual(v, nodes[0].P[k]) {
			return false
		}
	}
	return true
}
