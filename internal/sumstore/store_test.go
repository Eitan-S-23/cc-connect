package sumstore

import (
	"sync"
	"testing"
	"time"
)

func TestSumConcurrentAndReopen(t *testing.T) {
	dir := t.TempDir()
	open := func() *Store {
		s, err := Open(dir, time.FixedZone("local", 8*3600))
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	s := open()
	at := time.Date(2026, 12, 15, 18, 0, 0, 0, time.UTC)
	k := Key{Project: "one", Agent: "sample"}
	var wg sync.WaitGroup
	for range 40 {
		wg.Go(func() { s.Record(at, k, Stats{Turns: 1}) })
	}
	wg.Wait()
	rows, err := s.Query("2026-12-16", "2026-12-16", "one")
	k.Day = "2026-12-16"
	if err != nil || rows[k].Turns != 40 {
		t.Fatal(rows, err)
	}
	s.Record(at, k, Stats{Turns: 1, Failures: 1})
	s.Record(at, Key{Project: "two"}, Stats{Turns: 2})
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	s = open()
	defer func() {
		if err := s.Close(); err != nil {
			t.Error(err)
		}
	}()
	rows, err = s.Query("", "2026-12-16", "one")
	if err != nil || len(rows) != 1 || rows[k].Turns != 41 || rows[k].Failures != 1 {
		t.Fatal(rows, err)
	}
}
