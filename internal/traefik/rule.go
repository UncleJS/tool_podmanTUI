// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 UncleJS

package traefik

import "strings"

// tokKind is a rule token type.
type tokKind int

const (
	tokAnd tokKind = iota
	tokOr
	tokNot
	tokLParen
	tokRParen
	tokMatcher
)

// ruleToken is one token of a router rule.
type ruleToken struct {
	kind tokKind
	name string   // matcher name
	args []string // matcher arguments, unquoted
}

// parseRule returns the hosts and paths of the positive Host/HostSNI and
// Path/PathPrefix matchers of a router rule (those not under a "!"). It does
// not evaluate the rule and never fails: malformed parts are skipped.
func parseRule(rule string) (hosts []string, paths []PathMatch) {
	p := ruleParser{toks: tokenizeRule(rule)}
	for p.pos < len(p.toks) {
		p.expr(false)
		if p.pos < len(p.toks) {
			p.pos++ // stray ")"
		}
	}
	return p.hosts, p.paths
}

func isIdentByte(b byte) bool {
	return b == '_' || b >= '0' && b <= '9' || b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z'
}

func isSpaceByte(b byte) bool {
	return b == ' ' || b == '\t' || b == '\n' || b == '\r'
}

// tokenizeRule splits a rule into operators, parentheses and matchers.
func tokenizeRule(s string) []ruleToken {
	var toks []ruleToken
	for i := 0; i < len(s); {
		c := s[i]
		switch {
		case isSpaceByte(c):
			i++
		case strings.HasPrefix(s[i:], "&&"):
			toks = append(toks, ruleToken{kind: tokAnd})
			i += 2
		case strings.HasPrefix(s[i:], "||"):
			toks = append(toks, ruleToken{kind: tokOr})
			i += 2
		case c == '!':
			toks = append(toks, ruleToken{kind: tokNot})
			i++
		case c == '(':
			toks = append(toks, ruleToken{kind: tokLParen})
			i++
		case c == ')':
			toks = append(toks, ruleToken{kind: tokRParen})
			i++
		case isIdentByte(c):
			j := i
			for j < len(s) && isIdentByte(s[j]) {
				j++
			}
			k := j
			for k < len(s) && isSpaceByte(s[k]) {
				k++
			}
			if k < len(s) && s[k] == '(' {
				args, end := ruleArgs(s, k+1)
				toks = append(toks, ruleToken{kind: tokMatcher, name: s[i:j], args: args})
				i = end
			} else {
				i = j // stray word
			}
		default:
			i++
		}
	}
	return toks
}

// ruleArgs reads matcher arguments from s[i:] up to and including the
// closing ")". It returns the arguments and the index after ")".
func ruleArgs(s string, i int) (args []string, end int) {
	for i < len(s) {
		c := s[i]
		switch {
		case isSpaceByte(c) || c == ',':
			i++
		case c == ')':
			return args, i + 1
		case c == '`' || c == '"' || c == '\'':
			var b strings.Builder
			j := i + 1
			for ; j < len(s) && s[j] != c; j++ {
				if c != '`' && s[j] == '\\' && j+1 < len(s) {
					j++
				}
				b.WriteByte(s[j])
			}
			args = append(args, b.String())
			i = j + 1
		default: // unquoted argument, tolerated
			j := i
			for j < len(s) && s[j] != ',' && s[j] != ')' {
				j++
			}
			if a := strings.TrimSpace(s[i:j]); a != "" {
				args = append(args, a)
			}
			i = j
		}
	}
	return args, len(s)
}

// ruleParser walks the tokens, tracking negation, and collects values.
type ruleParser struct {
	toks  []ruleToken
	pos   int
	hosts []string
	paths []PathMatch
}

// expr parses term (("&&" | "||") term)* up to a ")" or the end.
func (p *ruleParser) expr(neg bool) {
	p.term(neg)
	for p.pos < len(p.toks) {
		switch p.toks[p.pos].kind {
		case tokRParen:
			return
		case tokAnd, tokOr:
			p.pos++
			p.term(neg)
		default: // missing operator, tolerated
			p.term(neg)
		}
	}
}

// term parses "!" term, "(" expr ")" or a matcher. It consumes nothing only
// at a ")" or the end.
func (p *ruleParser) term(neg bool) {
	if p.pos >= len(p.toks) {
		return
	}
	t := p.toks[p.pos]
	switch t.kind {
	case tokNot:
		p.pos++
		p.term(!neg)
	case tokLParen:
		p.pos++
		p.expr(neg)
		if p.pos < len(p.toks) && p.toks[p.pos].kind == tokRParen {
			p.pos++
		}
	case tokMatcher:
		p.pos++
		if !neg {
			p.collect(t)
		}
	case tokAnd, tokOr:
		p.pos++ // stray operator
	}
}

// collect records the values of a positive matcher.
func (p *ruleParser) collect(t ruleToken) {
	for _, a := range t.args {
		switch strings.ToLower(t.name) {
		case "host", "hostheader":
			p.addHost(a)
		case "hostsni":
			if a != "*" {
				p.addHost(a)
			}
		case "path":
			p.addPath(PathMatch{Value: a})
		case "pathprefix":
			p.addPath(PathMatch{Value: a, Prefix: true})
		}
	}
}

func (p *ruleParser) addHost(h string) {
	if h == "" {
		return
	}
	for _, x := range p.hosts {
		if x == h {
			return
		}
	}
	p.hosts = append(p.hosts, h)
}

func (p *ruleParser) addPath(m PathMatch) {
	if m.Value == "" {
		return
	}
	for _, x := range p.paths {
		if x == m {
			return
		}
	}
	p.paths = append(p.paths, m)
}
