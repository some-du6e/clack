package css

// Which elements a state can restyle.
//
// A selector is matched a compound at a time, each against one element, so
// an element's :hover (or :focus, :active, …) changes what some rule
// matches only where a compound that looks at that state is one the
// element otherwise fits: `.row:hover .tools` for an element with class
// row, whoever the rule styles. Everywhere else the state changes nothing,
// for the element, its descendants, its siblings or an ancestor's :has().

// stateCompound is a compound with a pseudo-class that reads an element's
// state.
type stateCompound struct {
	bits State // the states it reads
	// on are what an element has to fit for the compound to be matched
	// against it with that state deciding: the compound, and those around
	// it whose :is() or :not() it is in (.a:is(:hover, :focus))
	on []*compound
}

// stateBits is the states a pseudo-class reads (matchPseudo).
func stateBits(k pcKind) State {
	switch k {
	case pcHover:
		return StateHover
	case pcFocus:
		return StateFocus
	case pcFocusVisible:
		return StateFocusVisible
	case pcFocusWithin:
		return StateFocusWithin | StateFocus
	case pcActive:
		return StateActive
	case pcChecked:
		return StateChecked
	case pcDisabled, pcEnabled, pcReadOnly, pcReadWrite:
		return StateDisabled
	case pcEmpty:
		return StateEmpty
	case pcPlaceholderShown:
		return StatePlaceholderShown
	}
	return 0
}

// addStates notes sel's compounds that look at a state.
func (s *snapshot) addStates(sel *complexSel) { s.addStatesIn(sel, nil) }

// addStatesIn is addStates for a selector in an :is() or :not() of the
// compounds around, which its subject has to fit too.
func (s *snapshot) addStatesIn(sel *complexSel, around []*compound) {
	if sel.never {
		return
	}
	for i := range sel.comps {
		c := &sel.comps[i]
		var on []*compound
		if i == 0 { // the subject: the element the selector around is matched against
			on = append(on, around...)
		}
		on = append(on, c)
		var bits State
		for j := range c.pcs {
			pc := &c.pcs[j]
			bits |= stateBits(pc.kind)
			for _, in := range pc.sels {
				if pc.kind == pcIs || pc.kind == pcNot {
					s.addStatesIn(in, on)
				} else { // :has(), :nth-child(of): other elements'
					s.addStatesIn(in, nil)
				}
			}
		}
		if bits != 0 {
			s.states = append(s.states, stateCompound{bits: bits, on: on})
		}
	}
}

// mayFit reports whether el fits what of c no state decides. It errs to
// true: the pseudo-classes left out may still say no.
func mayFit(c *compound, el Element) bool {
	if c.anchor {
		return true
	}
	if c.tag != "" && el.Tag() != c.tag || c.id != "" && el.ID() != c.id {
		return false
	}
	for _, cl := range c.classes {
		if !el.HasClass(cl) {
			return false
		}
	}
	for i := range c.attrs {
		if !matchAttr(&c.attrs[i], el) {
			return false
		}
	}
	for i := range c.pcs {
		pc := &c.pcs[i]
		if pc.kind != pcIs {
			continue
		}
		fits := false
		for _, in := range pc.sels { // CSS nesting's & is an :is()
			if !in.never && mayFit(&in.comps[0], el) {
				fits = true
				break
			}
		}
		if !fits {
			return false
		}
	}
	return true
}

// StateMatters reports whether el gaining or losing one of the states bit
// may change what any rule matches, on el or on an element around it. A
// caller that restyles for a hover asks first: most elements a pointer
// crosses have no rule that would tell.
func (e *Engine) StateMatters(el Element, bit State) bool {
	if e == nil {
		return false
	}
	s := e.impl.snap.Load()
	if s == nil {
		return false
	}
next:
	for i := range s.states {
		sc := &s.states[i]
		if sc.bits&bit == 0 {
			continue
		}
		for _, c := range sc.on {
			if !mayFit(c, el) {
				continue next
			}
		}
		return true
	}
	return false
}
