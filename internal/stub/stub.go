// Package stub marks code paths whose interface is settled but whose
// behaviour is not implemented yet.
//
// Every use of ErrNotImplemented is a promise that a function exists to fix
// the shape of its package and that filling it in is the next step. The
// package disappears with its last user.
package stub

import "errors"

// ErrNotImplemented is returned by a function that has a final signature and
// no implementation.
var ErrNotImplemented = errors.New("not implemented")
