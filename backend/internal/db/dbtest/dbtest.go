// Package dbtest helps tests outside the db package to work with a database.
// New creates one like that of a new install. Fail makes chosen operations fail,
// so that error handling can be tested without test hooks in production code.
//
// It imports only the db package, so tests in any other package can use it
// without an import cycle.
package dbtest

import (
	"errors"
	"sync/atomic"
	"testing"

	"gorm.io/gorm"
)

// ErrInjected is the error that a failing operation returns.
var ErrInjected = errors.New("injected database error")

// Op is a kind of database operation.
type Op string

// The operations that Fail can target. Read covers First, Find, Count and Pluck.
const (
	Read   Op = "read"
	Create Op = "create"
	Update Op = "update"
	Delete Op = "delete"
)

// Fail makes operations of one kind on a table return ErrInjected, after letting
// the first skip of them through. It lasts until the test ends or the returned
// function is called.
func Fail(t *testing.T, database *gorm.DB, op Op, table string, skip int) (restore func()) {
	t.Helper()

	// Background workers can still use the database while the test ends.
	var active atomic.Bool
	active.Store(true)
	var toSkip atomic.Int64
	toSkip.Store(int64(skip))
	hook := func(tx *gorm.DB) {
		if !active.Load() || tx.Statement.Table != table {
			return
		}
		if toSkip.Add(-1) >= 0 {
			return
		}
		_ = tx.AddError(ErrInjected)
	}

	name := "dbtest:" + t.Name() + ":" + string(op) + ":" + table
	callbacks := database.Callback()
	var err error
	switch op {
	case Read:
		err = callbacks.Query().Before("gorm:query").Register(name, hook)
	case Create:
		err = callbacks.Create().Before("gorm:create").Register(name, hook)
	case Update:
		err = callbacks.Update().Before("gorm:update").Register(name, hook)
	case Delete:
		err = callbacks.Delete().Before("gorm:delete").Register(name, hook)
	default:
		t.Fatalf("unknown database operation %q", op)
	}
	if err != nil {
		t.Fatalf("Failed to register the failing %s on %s: %v", op, table, err)
	}

	restore = func() { active.Store(false) }
	t.Cleanup(restore)
	return restore
}
