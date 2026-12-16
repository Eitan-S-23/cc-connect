// Package sumstore keeps daily counters, never message bodies or session IDs.
package sumstore

import (
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"time"

	_ "modernc.org/sqlite"
)

type Key struct{ Day, Project, Agent, Provider, Model string }

// Samples distinguishes a measured zero from an unavailable measurement.
type Counter struct{ Value, Samples int64 }

func (c *Counter) Observe(v int) {
	if v >= 0 {
		c.Value += int64(v)
		c.Samples++
	}
}
func (c *Counter) add(v Counter) { c.Value += v.Value; c.Samples += v.Samples }

type Stats struct {
	Total, Hits                                  Counter
	Turns, Failures, Retries, Tools              int64
	Input, Output, Read, Write, Reasoning, Calls Counter
	CacheBase, TimedOutput                       int64
	Elapsed                                      time.Duration
}

func (s *Stats) Add(v Stats) {
	s.Turns += v.Turns
	s.Failures += v.Failures
	s.Retries += v.Retries
	s.Tools += v.Tools
	s.Total.add(v.Total)
	s.Hits.add(v.Hits)
	s.Input.add(v.Input)
	s.Output.add(v.Output)
	s.Read.add(v.Read)
	s.Write.add(v.Write)
	s.Reasoning.add(v.Reasoning)
	s.Calls.add(v.Calls)
	s.CacheBase += v.CacheBase
	s.TimedOutput += v.TimedOutput
	s.Elapsed += v.Elapsed
}

type Store struct {
	db         *sql.DB
	loc        *time.Location
	mu         sync.Mutex
	pending    map[Key]Stats
	closed     bool
	flushMu    sync.Mutex
	stop, done chan struct{}
}

func Open(dir string, loc *time.Location) (*Store, error) {
	if loc == nil {
		loc = time.UTC
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	path := filepath.Join(dir, "usage-daily.sqlite")
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	if err = f.Close(); err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if _, err = db.Exec(`PRAGMA busy_timeout=3000; PRAGMA journal_mode=WAL;
 CREATE TABLE IF NOT EXISTS daily(day TEXT, project TEXT, agent TEXT, provider TEXT, model TEXT, counters BLOB NOT NULL,
 PRIMARY KEY(day,project,agent,provider,model)) WITHOUT ROWID`); err != nil {
		_ = db.Close()
		return nil, err
	}
	s := &Store{db: db, loc: loc, pending: make(map[Key]Stats), stop: make(chan struct{}), done: make(chan struct{})}
	go s.run()
	return s, nil
}
func (s *Store) Date(t time.Time) string { return t.In(s.loc).Format(time.DateOnly) }
func (s *Store) Record(at time.Time, k Key, v Stats) {
	k.Day = s.Date(at)
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.closed {
		s.merge(k, v)
	}
}
func (s *Store) merge(k Key, v Stats) { a := s.pending[k]; a.Add(v); s.pending[k] = a }
func (s *Store) run() {
	defer close(s.done)
	t := time.NewTicker(time.Second)
	defer t.Stop()
	for {
		select {
		case <-s.stop:
			return
		case <-t.C:
			if err := s.flush(); err != nil {
				slog.Warn("sum: will retry daily write", "error", err)
			}
		}
	}
}
func (s *Store) Close() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	close(s.stop)
	s.mu.Unlock()
	<-s.done
	return errors.Join(s.flush(), s.db.Close())
}

// Swap batches before doing I/O so agent streams never wait on SQLite.
func (s *Store) flush() (err error) {
	s.flushMu.Lock()
	defer s.flushMu.Unlock()
	s.mu.Lock()
	batch := s.pending
	if len(batch) == 0 {
		s.mu.Unlock()
		return nil
	}
	s.pending = make(map[Key]Stats)
	s.mu.Unlock()
	defer func() {
		if err != nil {
			s.mu.Lock()
			defer s.mu.Unlock()
			for k, v := range batch {
				s.merge(k, v)
			}
		}
	}()
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	for k, v := range batch {
		var data []byte
		err = tx.QueryRow(`SELECT counters FROM daily WHERE day=? AND project=? AND agent=? AND provider=? AND model=?`, k.Day, k.Project, k.Agent, k.Provider, k.Model).Scan(&data)
		if err == nil {
			var old Stats
			if err = json.Unmarshal(data, &old); err != nil {
				return err
			}
			v.Add(old)
		} else if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		data, err = json.Marshal(v)
		if err != nil {
			return err
		}
		if _, err = tx.Exec(`INSERT OR REPLACE INTO daily VALUES(?,?,?,?,?,?)`, k.Day, k.Project, k.Agent, k.Provider, k.Model, data); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Store) Query(first, last, project string) (result map[Key]Stats, err error) {
	if err := s.flush(); err != nil {
		return nil, err
	}
	rows, err := s.db.Query(`SELECT day,project,agent,provider,model,counters FROM daily WHERE day BETWEEN ? AND ? AND (?='' OR project=?)`, first, last, project, project)
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, rows.Close()) }()
	out := make(map[Key]Stats)
	for rows.Next() {
		var k Key
		var data []byte
		var v Stats
		if err = rows.Scan(&k.Day, &k.Project, &k.Agent, &k.Provider, &k.Model, &data); err != nil {
			return nil, err
		}
		if err = json.Unmarshal(data, &v); err != nil {
			return nil, err
		}
		out[k] = v
	}
	return out, rows.Err()
}
