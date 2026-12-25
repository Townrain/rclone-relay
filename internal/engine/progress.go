package engine

import (
	"fmt"
	"sync"
	"time"
)

// ProgressSnapshot captures live state of an upload or restore task for CLI and native GUI.
type ProgressSnapshot struct {
	TaskID        string    `json:"task_id"`
	Kind          string    `json:"kind"`            // upload | restore
	Mode          string    `json:"mode"`            // direct | slice | restore
	Phase         string    `json:"phase"`           // idle | scan | transfer | slice | verify | delete | restore | done | failed | cancelled
	Active        bool      `json:"active"`
	Source        string    `json:"source,omitempty"`
	Destination   string    `json:"destination,omitempty"`
	TotalBytes    int64     `json:"total_bytes"`
	DoneBytes     int64     `json:"done_bytes"`
	Percent       float64   `json:"percent"`
	SpeedBps      float64   `json:"speed_bps"`
	EtaSec        float64   `json:"eta_sec"`
	Stalled       bool      `json:"stalled"`
	SliceIndex    int       `json:"slice_index,omitempty"`
	SliceTotal    int       `json:"slice_total,omitempty"`
	SliceName     string    `json:"slice_name,omitempty"`
	SliceBytes    int64     `json:"slice_bytes,omitempty"`
	SliceDone     int64     `json:"slice_done,omitempty"`
	SlicePercent  float64   `json:"slice_percent,omitempty"`
	SkippedSlices int       `json:"skipped_slices,omitempty"`
	Message       string    `json:"message"`
	Error         string    `json:"error,omitempty"`
	MD5           string    `json:"md5,omitempty"`
	SHA256        string    `json:"sha256,omitempty"`
	ReceiptPath   string    `json:"receipt_path,omitempty"`
	StartedAt     time.Time `json:"started_at,omitempty"`
	UpdatedAt     time.Time `json:"updated_at"`
	ElapsedSec    float64   `json:"elapsed_sec"`
	Logs          []string  `json:"logs"`
}

// SpeedTracker computes smoothed speed, ETA, and stall state monotonically.
type SpeedTracker struct {
	mu             sync.Mutex
	totalBytes     int64
	doneBytes      int64
	lastTickBytes  int64
	lastTickTime   time.Time
	lastGrowthTime time.Time
	smoothSpeed    float64
	stallThreshold time.Duration
}

func NewSpeedTracker(totalBytes int64, stallSec int) *SpeedTracker {
	now := time.Now()
	if stallSec <= 0 {
		stallSec = 20
	}
	return &SpeedTracker{
		totalBytes:     totalBytes,
		lastTickTime:   now,
		lastGrowthTime: now,
		stallThreshold: time.Duration(stallSec) * time.Second,
	}
}

func (s *SpeedTracker) AddBytes(delta int64) {
	if delta <= 0 {
		return
	}
	s.mu.Lock()
	s.doneBytes += delta
	s.lastGrowthTime = time.Now()
	s.mu.Unlock()
}

func (s *SpeedTracker) SubBytes(delta int64) {
	if delta <= 0 {
		return
	}
	s.mu.Lock()
	s.doneBytes -= delta
	if s.doneBytes < 0 {
		s.doneBytes = 0
	}
	if s.lastTickBytes > s.doneBytes {
		s.lastTickBytes = s.doneBytes
	}
	s.mu.Unlock()
}

func (s *SpeedTracker) SetDoneBytes(v int64) {
	if v < 0 {
		v = 0
	}
	s.mu.Lock()
	if v > s.doneBytes {
		s.lastGrowthTime = time.Now()
	} else if v < s.lastTickBytes {
		s.lastTickBytes = v
	}
	s.doneBytes = v
	s.mu.Unlock()
}

func (s *SpeedTracker) Sample() (done int64, pct float64, speed float64, eta float64, stalled bool) {
	s.mu.Lock()
	defer s.mu.Unlock()

	now := time.Now()
	dt := now.Sub(s.lastTickTime).Seconds()
	db := s.doneBytes - s.lastTickBytes
	if dt >= 0.25 {
		inst := float64(db) / dt
		if inst < 0 || inst > 2*1024*1024*1024 { // guard against bogus spikes (>2GB/s)
			inst = 0
		}
		if inst > 0 {
			if s.smoothSpeed <= 0 {
				s.smoothSpeed = inst
			} else {
				s.smoothSpeed = s.smoothSpeed*0.6 + inst*0.4
			}
		} else {
			s.smoothSpeed *= 0.8
		}
		s.lastTickBytes = s.doneBytes
		s.lastTickTime = now
	}

	done = s.doneBytes
	if s.totalBytes > 0 {
		pct = float64(done) / float64(s.totalBytes) * 100.0
		if pct > 100 {
			pct = 100
		}
	}
	speed = s.smoothSpeed
	eta = -1
	if speed > 1024 && s.totalBytes > done {
		eta = float64(s.totalBytes-done) / speed
	}
	stalled = now.Sub(s.lastGrowthTime) > s.stallThreshold
	return
}

// LogRing keeps a bounded recent log buffer with timestamps.
type LogRing struct {
	mu    sync.Mutex
	max   int
	lines []string
}

func NewLogRing(max int) *LogRing {
	if max <= 0 {
		max = 120
	}
	return &LogRing{max: max}
}

func (l *LogRing) Add(format string, args ...any) string {
	msg := fmt.Sprintf(format, args...)
	line := fmt.Sprintf("[%s] %s", time.Now().Format("15:04:05"), msg)
	l.mu.Lock()
	l.lines = append(l.lines, line)
	if len(l.lines) > l.max {
		l.lines = l.lines[len(l.lines)-l.max:]
	}
	l.mu.Unlock()
	return line
}

func (l *LogRing) Snapshot() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	cp := make([]string, len(l.lines))
	copy(cp, l.lines)
	return cp
}
