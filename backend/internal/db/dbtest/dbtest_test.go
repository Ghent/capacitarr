package dbtest_test

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"

	"gorm.io/gorm"

	"capacitarr/internal/config"
	"capacitarr/internal/db"
	"capacitarr/internal/db/dbtest"
)

// TestNew_MatchesNewInstall compares the copy with the database the app creates
// when it starts for the first time.
func TestNew_MatchesNewInstall(t *testing.T) {
	installed, err := db.Init(&config.Config{Database: ":memory:"})
	if err != nil {
		t.Fatalf("Failed to create a database like the app: %v", err)
	}
	t.Cleanup(func() {
		if sqlDB, err := installed.DB(); err == nil {
			_ = sqlDB.Close()
		}
	})
	database := dbtest.New(t)

	want, got := schema(t, installed), schema(t, database)
	if len(want) == 0 {
		t.Fatal("The installed database has no schema, so there is nothing to compare")
	}
	if !maps.Equal(want, got) {
		t.Errorf("Schema differs from a new install\nwant: %v\ngot:  %v", want, got)
	}

	for name := range want {
		table, isTable := strings.CutPrefix(name, "table ")
		if !isTable {
			continue
		}
		want, got := rows(t, installed, table), rows(t, database, table)
		if !slices.Equal(want, got) {
			t.Errorf("Rows in %s differ from a new install\nwant: %v\ngot:  %v", table, want, got)
		}
	}

	for _, pragma := range []string{"foreign_keys", "journal_mode", "user_version", "page_size"} {
		if want, got := pragmaValue(t, installed, pragma), pragmaValue(t, database, pragma); want != got {
			t.Errorf("PRAGMA %s = %s, want %s as in a new install", pragma, got, want)
		}
	}
}

// TestNew_CopiesAreIndependent checks that a change is only visible in the
// database it was made in, also when tests run in parallel.
func TestNew_CopiesAreIndependent(t *testing.T) {
	for i := range 8 {
		t.Run(fmt.Sprintf("copy %d", i), func(t *testing.T) {
			t.Parallel()
			database := dbtest.New(t)

			name := fmt.Sprintf("Radarr %d", i)
			if err := database.Create(&db.IntegrationConfig{Type: "radarr", Name: name, URL: "http://localhost:7878", APIKey: "key"}).Error; err != nil {
				t.Fatalf("Failed to add an integration: %v", err)
			}
			if err := database.Exec("DROP TABLE lifetime_stats").Error; err != nil {
				t.Fatalf("Failed to drop a table: %v", err)
			}

			var names []string
			if err := database.Model(&db.IntegrationConfig{}).Pluck("name", &names).Error; err != nil {
				t.Fatalf("Failed to read the integrations: %v", err)
			}
			if !slices.Equal(names, []string{name}) {
				t.Errorf("Integrations = %v, want only %q", names, name)
			}
			if !dbtest.New(t).Migrator().HasTable("lifetime_stats") {
				t.Error("A new copy is missing a table that was dropped in another one")
			}
		})
	}
}

// schema returns the SQL of every table, index, trigger, and view by type and name.
func schema(t *testing.T, database *gorm.DB) map[string]string {
	t.Helper()
	var objects []struct{ Type, Name, SQL string }
	if err := database.Raw("SELECT type, name, COALESCE(sql, '') AS sql FROM sqlite_schema").Scan(&objects).Error; err != nil {
		t.Fatalf("Failed to read the schema: %v", err)
	}
	result := make(map[string]string, len(objects))
	for _, o := range objects {
		result[o.Type+" "+o.Name] = o.SQL
	}
	return result
}

// rows returns the rows of a table as text, without the columns that hold the
// time at which they were written.
func rows(t *testing.T, database *gorm.DB, table string) []string {
	t.Helper()
	var records []map[string]any
	if err := database.Table(table).Find(&records).Error; err != nil {
		t.Fatalf("Failed to read %s: %v", table, err)
	}
	result := make([]string, 0, len(records))
	for _, record := range records {
		for _, column := range []string{"created_at", "updated_at", "last_completed", "tstamp"} {
			delete(record, column)
		}
		result = append(result, fmt.Sprint(record)) // fmt prints maps sorted by key
	}
	slices.Sort(result)
	return result
}

func pragmaValue(t *testing.T, database *gorm.DB, name string) string {
	t.Helper()
	var value string
	if err := database.Raw("PRAGMA " + name).Scan(&value).Error; err != nil {
		t.Fatalf("Failed to read PRAGMA %s: %v", name, err)
	}
	return value
}
