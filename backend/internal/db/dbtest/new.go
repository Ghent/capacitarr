package dbtest

import (
	"context"
	"fmt"
	"sync"
	"testing"

	"github.com/ncruces/go-sqlite3"
	"github.com/ncruces/go-sqlite3/driver"
	"github.com/ncruces/go-sqlite3/ext/serdes"
	"github.com/ncruces/go-sqlite3/gormlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"capacitarr/internal/db"
)

// New returns an in-memory database with the schema and rows of a new install:
// all migrations applied, and the default preferences. Scoring factor weights
// are not included, because the app adds them separately at startup.
//
// Every test gets its own copy, so tests can change it freely and run in
// parallel. The migrations run only once per test binary, because running them
// for every test takes much longer than the tests themselves.
func New(t testing.TB) *gorm.DB {
	t.Helper()

	data, err := newInstall()
	if err != nil {
		t.Fatalf("Failed to create the test database: %v", err)
	}
	database, err := open()
	if err != nil {
		t.Fatalf("Failed to open a test database: %v", err)
	}
	t.Cleanup(func() { closeDB(database) })

	err = withConn(database, func(conn *sqlite3.Conn) error {
		return serdes.Deserialize(conn, "main", data)
	})
	if err != nil {
		t.Fatalf("Failed to copy the test database: %v", err)
	}
	return database
}

// newInstall returns the content of a new database. It is made by the real
// migrations, so it cannot differ from what users get.
var newInstall = sync.OnceValues(func() ([]byte, error) {
	database, err := open()
	if err != nil {
		return nil, err
	}
	defer closeDB(database)

	sqlDB, err := database.DB()
	if err != nil {
		return nil, err
	}
	if err := db.RunMigrations(sqlDB); err != nil {
		return nil, err
	}
	// The values come from the defaults on the PreferenceSet model, as in db.Init.
	if err := database.FirstOrCreate(&db.PreferenceSet{}, db.PreferenceSet{ID: 1}).Error; err != nil {
		return nil, fmt.Errorf("create default preferences: %w", err)
	}

	var data []byte
	err = withConn(database, func(conn *sqlite3.Conn) error {
		data, err = serdes.Serialize(conn, "main")
		return err
	})
	return data, err
})

// open returns an empty in-memory database. Each connection to ":memory:" has a
// database of its own, so the pool is limited to one connection, as in the app.
func open() (*gorm.DB, error) {
	database, err := gorm.Open(gormlite.Open(":memory:"), &gorm.Config{
		Logger: logger.Default.LogMode(logger.Silent),
	})
	if err != nil {
		return nil, err
	}
	sqlDB, err := database.DB()
	if err != nil {
		return nil, err
	}
	sqlDB.SetMaxOpenConns(1)
	return database, nil
}

func closeDB(database *gorm.DB) {
	if sqlDB, err := database.DB(); err == nil {
		_ = sqlDB.Close()
	}
}

// withConn calls fn with the SQLite connection behind database.
func withConn(database *gorm.DB, fn func(*sqlite3.Conn) error) error {
	sqlDB, err := database.DB()
	if err != nil {
		return err
	}
	conn, err := sqlDB.Conn(context.Background())
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close() }()

	return conn.Raw(func(driverConn any) error {
		c, ok := driverConn.(driver.Conn)
		if !ok {
			return fmt.Errorf("unexpected driver connection %T", driverConn)
		}
		return fn(c.Raw())
	})
}
