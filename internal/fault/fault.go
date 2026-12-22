// Package fault is the register of what can go wrong (docs/faults.md): each cause one Kind, with its
// code, its HTTP status and what it means, in kinds.go alone. A refusal is answered by a Kind,
// never by a code or a status written where it happens, so two causes cannot share words by
// accident, and a cause without words on the page does not compile there (faults.gen.ts).
//
// An error says its cause where it is made: a sentinel by New or Under, a typed error by a method
// Fault. Of reads it back, whatever wraps it.
package fault

import (
	"context"
	"errors"
	"net/http"
	"slices"
)

// Kind is one registered cause.
type Kind struct {
	Code   string
	Status int
	Means  string // for docs and the generated types, one line
	// Told: the message says the cause itself (which field, whose right): the page shows it as it
	// is. Any other kind has the page's own words, "code.<Code>" in both languages.
	Told bool
	// Broad: only says that it did not go, as one of several causes. Of prefers any other kind the
	// same error carries.
	Broad bool
}

var kinds = map[string]*Kind{}

func register(k Kind) *Kind {
	if k.Code == "" || k.Status < 400 || k.Status > 599 || k.Means == "" {
		panic("fault: a kind has a code, a status and a meaning: " + k.Code)
	}
	if kinds[k.Code] != nil {
		panic("fault: registered twice: " + k.Code)
	}
	kinds[k.Code] = &k
	return &k
}

// At is k answered with another status, where a route's callers are promised it.
func (k *Kind) At(status int) *Kind {
	c := *k
	c.Status = status
	return &c
}

// Is reports whether k is the cause of (however it is answered: At).
func (k *Kind) Is(of *Kind) bool { return k != nil && of != nil && k.Code == of.Code }

// All is every kind, by code.
func All() []*Kind {
	out := make([]*Kind, 0, len(kinds))
	for _, k := range kinds {
		out = append(out, k)
	}
	slices.SortFunc(out, func(a, b *Kind) int {
		if a.Code < b.Code {
			return -1
		}
		return 1
	})
	return out
}

// Find is the kind of code, as another Iridium says it; nil: none registered here.
func Find(code string) *Kind { return kinds[code] }

type fault struct {
	kind  *Kind
	text  string
	under error
}

func (e *fault) Error() string { return e.text }
func (e *fault) Fault() *Kind  { return e.kind }
func (e *fault) Unwrap() error { return e.under }

// New is an error of cause k.
func New(k *Kind, text string) error { return Under(nil, k, text) }

// Under is an error of cause k that is also parent (errors.Is), a wider one callers know.
func Under(parent error, k *Kind, text string) error {
	if k == nil {
		panic("fault: an error of no kind: " + text)
	}
	return &fault{kind: k, text: text, under: parent}
}

// As is err with its cause said to be k, its words kept.
func As(k *Kind, err error) error { return Under(err, k, err.Error()) }

// Of is err's cause: the first that is not Broad of those it wraps, else the first Broad one, else
// Timeout for a deadline passed; nil, none registered (answered as Internal, and logged).
func Of(err error) *Kind {
	var broad *Kind
	var walk func(error) *Kind
	walk = func(err error) *Kind {
		if err == nil {
			return nil
		}
		if f, ok := err.(interface{ Fault() *Kind }); ok {
			if k := f.Fault(); k != nil && !k.Broad {
				return k
			} else if broad == nil {
				broad = k
			}
		}
		switch u := err.(type) {
		case interface{ Unwrap() error }:
			return walk(u.Unwrap())
		case interface{ Unwrap() []error }:
			for _, e := range u.Unwrap() {
				if k := walk(e); k != nil {
					return k
				}
			}
		}
		return nil
	}
	if k := walk(err); k != nil {
		return k
	}
	if broad == nil && errors.Is(err, context.DeadlineExceeded) {
		return Timeout
	}
	return broad
}

// OfStatus is the kind for an answer of status that named no cause (another program's).
func OfStatus(status int) *Kind {
	switch {
	case status == http.StatusBadRequest:
		return BadRequest
	case status == http.StatusForbidden:
		return NoPermission
	case status == http.StatusNotFound:
		return NotFound
	case status == http.StatusConflict:
		return Conflict.At(status)
	case status == http.StatusRequestEntityTooLarge:
		return TooLarge
	case status == http.StatusServiceUnavailable:
		return Unavailable
	}
	return Upstream.At(status)
}
