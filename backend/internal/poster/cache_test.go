package poster

import (
	"testing"
)

func TestCache_StoreGetDelete(t *testing.T) {
	dir := t.TempDir()
	cache, err := NewCache(dir)
	if err != nil {
		t.Fatalf("NewCache failed: %v", err)
	}

	key := CacheKey(1, "movie_12345", "abc123")
	data := []byte("fake poster data")

	// Store
	if err := cache.Store(key, data); err != nil {
		t.Fatalf("Store failed: %v", err)
	}

	// Has
	if !cache.Has(key) {
		t.Error("Expected Has=true after Store")
	}

	// Get
	got, found, err := cache.Get(key)
	if err != nil {
		t.Fatalf("Get failed: %v", err)
	}
	if !found {
		t.Fatal("Expected found=true after Store")
	}
	if string(got) != string(data) {
		t.Errorf("Expected %q, got %q", data, got)
	}

	// Delete
	if err := cache.Delete(key); err != nil {
		t.Fatalf("Delete failed: %v", err)
	}
	if cache.Has(key) {
		t.Error("Expected Has=false after Delete")
	}
}

func TestCache_GetMissing(t *testing.T) {
	dir := t.TempDir()
	cache, err := NewCache(dir)
	if err != nil {
		t.Fatalf("NewCache failed: %v", err)
	}

	_, found, err := cache.Get("nonexistent.jpg")
	if err != nil {
		t.Fatalf("Get failed: %v", err)
	}
	if found {
		t.Error("Expected found=false for missing key")
	}
}

func TestCache_DeleteMissing(t *testing.T) {
	dir := t.TempDir()
	cache, err := NewCache(dir)
	if err != nil {
		t.Fatalf("NewCache failed: %v", err)
	}

	// Should not error on missing key
	if err := cache.Delete("nonexistent.jpg"); err != nil {
		t.Fatalf("Delete failed on missing key: %v", err)
	}
}

func TestCache_Rename(t *testing.T) {
	cache, err := NewCache(t.TempDir())
	if err != nil {
		t.Fatalf("NewCache failed: %v", err)
	}
	if err := cache.Store("old.jpg", []byte("poster")); err != nil {
		t.Fatalf("Store failed: %v", err)
	}
	if err := cache.Rename("old.jpg", "new.jpg"); err != nil {
		t.Fatalf("Rename failed: %v", err)
	}
	data, found, err := cache.Get("new.jpg")
	if err != nil || !found || string(data) != "poster" {
		t.Errorf("Get(new) = %q, %v, %v; want the renamed poster", data, found, err)
	}
	if cache.Has("old.jpg") {
		t.Error("the old key still exists")
	}
}

func TestCacheKey(t *testing.T) {
	key := CacheKey(5, "movie_67890", "aabbcc")
	if key != "5_movie_67890_aabbcc.jpg" {
		t.Errorf("Expected '5_movie_67890_aabbcc.jpg', got %q", key)
	}
}
