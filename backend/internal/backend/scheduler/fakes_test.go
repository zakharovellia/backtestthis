package scheduler_test

import (
	"context"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/zakharovellia/backtestthis/backend/internal/backend/auth"
	"github.com/zakharovellia/backtestthis/backend/internal/backend/scheduler"
)

// fakeStore mimics the PostgreSQL store semantics in memory: second
// precision timestamps, case-insensitive unique names among non-deleted
// jobs, and runs newest first.
type fakeStore struct {
	jobs []scheduler.Job
	runs []scheduler.Run

	now func() time.Time
}

func newFakeStore() *fakeStore {
	return &fakeStore{now: func() time.Time { return time.Now().UTC().Truncate(time.Second) }}
}

// setClock installs a second-precision clock that advances by one second
// per call, so successive writes get distinct timestamps.
func (f *fakeStore) setClock(start time.Time) {
	current := start.Truncate(time.Second)
	f.now = func() time.Time {
		current = current.Add(time.Second)
		return current
	}
}

func (f *fakeStore) nameTaken(name, exceptID string) bool {
	for _, j := range f.jobs {
		if j.ID.String() != exceptID && !jobDeleted(j) && strings.EqualFold(j.Name, name) {
			return true
		}
	}
	return false
}

func (f *fakeStore) ListJobs(_ context.Context) ([]scheduler.Job, error) {
	live := []scheduler.Job{}
	for _, j := range f.jobs {
		if !jobDeleted(j) {
			live = append(live, j)
		}
	}
	sortJobs(live)
	for i := range live {
		live[i].LastRun = f.lastRun(live[i].ID)
	}
	return live, nil
}

func (f *fakeStore) GetJob(_ context.Context, id uuid.UUID) (scheduler.Job, error) {
	for _, j := range f.jobs {
		if j.ID == id && !jobDeleted(j) {
			return j, nil
		}
	}
	return scheduler.Job{}, scheduler.ErrNotFound
}

func (f *fakeStore) InsertJob(_ context.Context, job scheduler.Job) (scheduler.Job, error) {
	if f.nameTaken(job.Name, "") {
		return scheduler.Job{}, scheduler.ErrDuplicateName
	}
	job.ID = uuid.New()
	job.CreatedAt = f.now()
	job.UpdatedAt = job.CreatedAt
	f.jobs = append(f.jobs, job)
	return job, nil
}

func (f *fakeStore) UpdateJob(_ context.Context, job scheduler.Job, expectedUpdatedAt time.Time) (scheduler.Job, error) {
	for i := range f.jobs {
		stored := &f.jobs[i]
		if stored.ID != job.ID || jobDeleted(*stored) {
			continue
		}
		if !stored.UpdatedAt.Equal(expectedUpdatedAt.Truncate(time.Second)) {
			return scheduler.Job{}, scheduler.ErrStaleUpdate
		}
		if f.nameTaken(job.Name, job.ID.String()) {
			return scheduler.Job{}, scheduler.ErrDuplicateName
		}
		job.CreatedAt = stored.CreatedAt
		job.IsSystem = stored.IsSystem
		job.LastRunAt = stored.LastRunAt
		job.UpdatedAt = f.now()
		f.jobs[i] = job
		return job, nil
	}
	return scheduler.Job{}, scheduler.ErrNotFound
}

func (f *fakeStore) DeleteJob(_ context.Context, id uuid.UUID) error {
	for i := range f.jobs {
		if f.jobs[i].ID == id && !jobDeleted(f.jobs[i]) {
			now := f.now()
			f.jobs[i].DeletedAt = &now
			f.jobs[i].Enabled = false
			f.jobs[i].UpdatedAt = now
		}
	}
	for i := range f.runs {
		if f.runs[i].JobID == id && (f.runs[i].Status == scheduler.RunPending || f.runs[i].Status == scheduler.RunRunning) {
			now := f.now()
			f.runs[i].Status = scheduler.RunCancelled
			f.runs[i].FinishedAt = &now
		}
	}
	return nil
}

func (f *fakeStore) InsertRun(_ context.Context, run scheduler.Run, forbidOverlap bool) (scheduler.Run, error) {
	if forbidOverlap && f.hasActiveRun(run.JobID) {
		return scheduler.Run{}, scheduler.ErrActiveRun
	}
	run.ID = uuid.New()
	run.CreatedAt = f.now()
	f.runs = append(f.runs, run)
	return run, nil
}

func (f *fakeStore) ListRuns(_ context.Context, filter scheduler.RunsFilter) ([]scheduler.Run, int, error) {
	matched := []scheduler.Run{}
	for _, r := range f.runs {
		if filter.JobID != nil && r.JobID != *filter.JobID {
			continue
		}
		if filter.Status != nil && r.Status != *filter.Status {
			continue
		}
		matched = append(matched, r)
	}
	sortRunsDesc(matched)
	total := len(matched)
	if filter.Offset > len(matched) {
		matched = nil
	} else {
		matched = matched[filter.Offset:]
	}
	if filter.Limit < len(matched) {
		matched = matched[:filter.Limit]
	}
	return append([]scheduler.Run(nil), matched...), total, nil
}

// GetRun reads one run by id.
func (f *fakeStore) GetRun(_ context.Context, id uuid.UUID) (scheduler.Run, error) {
	for _, r := range f.runs {
		if r.ID == id {
			return r, nil
		}
	}
	return scheduler.Run{}, scheduler.ErrRunNotFound
}

// CancelRun moves a pending or running run to cancelled, else reports that
// it has already finished.
func (f *fakeStore) CancelRun(_ context.Context, id uuid.UUID) (scheduler.Run, error) {
	now := f.now()
	for i := range f.runs {
		if f.runs[i].ID != id {
			continue
		}
		if f.runs[i].Status != scheduler.RunPending && f.runs[i].Status != scheduler.RunRunning {
			return scheduler.Run{}, scheduler.ErrRunFinished
		}
		f.runs[i].Status = scheduler.RunCancelled
		f.runs[i].FinishedAt = &now
		return f.runs[i], nil
	}
	return scheduler.Run{}, scheduler.ErrRunNotFound
}

func (f *fakeStore) SeedSystemJobs(_ context.Context, jobs []scheduler.Job) error {
	for _, job := range jobs {
		if f.nameTaken(job.Name, "") {
			continue
		}
		job.ID = uuid.New()
		job.CreatedAt = f.now()
		job.UpdatedAt = job.CreatedAt
		f.jobs = append(f.jobs, job)
	}
	return nil
}

func (f *fakeStore) hasActiveRun(jobID uuid.UUID) bool {
	for _, r := range f.runs {
		if r.JobID == jobID && (r.Status == scheduler.RunPending || r.Status == scheduler.RunRunning) {
			return true
		}
	}
	return false
}

func (f *fakeStore) lastRun(jobID uuid.UUID) *scheduler.Run {
	var last *scheduler.Run
	for i := range f.runs {
		if f.runs[i].JobID != jobID {
			continue
		}
		if last == nil || runNewer(f.runs[i], *last) {
			run := f.runs[i]
			last = &run
		}
	}
	return last
}

func runNewer(a, b scheduler.Run) bool {
	if !a.CreatedAt.Equal(b.CreatedAt) {
		return a.CreatedAt.After(b.CreatedAt)
	}
	return a.ID.String() > b.ID.String()
}

func sortJobs(jobs []scheduler.Job) {
	less := func(i, j int) bool {
		if jobs[i].IsSystem != jobs[j].IsSystem {
			return jobs[i].IsSystem
		}
		return strings.ToLower(jobs[i].Name) < strings.ToLower(jobs[j].Name)
	}
	for i := 1; i < len(jobs); i++ {
		for k := i; k > 0 && less(k, k-1); k-- {
			jobs[k], jobs[k-1] = jobs[k-1], jobs[k]
		}
	}
}

func sortRunsDesc(runs []scheduler.Run) {
	less := func(i, j int) bool { return runNewer(runs[i], runs[j]) }
	for i := 1; i < len(runs); i++ {
		for k := i; k > 0 && less(k, k-1); k-- {
			runs[k], runs[k-1] = runs[k-1], runs[k]
		}
	}
}

// jobDeleted reports whether the soft-delete mark is set.
func jobDeleted(j scheduler.Job) bool { return j.DeletedAt != nil }

// fakeAuthStore implements just enough of auth.Store for the scheduler
// contract tests to authenticate cookies and bearers.
type fakeAuthStore struct {
	users    []auth.User
	sessions map[string]auth.Session
	tokens   map[string]auth.ServiceToken
}

func newFakeAuthStore() *fakeAuthStore {
	return &fakeAuthStore{
		sessions: map[string]auth.Session{},
		tokens:   map[string]auth.ServiceToken{},
	}
}

func (f *fakeAuthStore) UpsertUser(_ context.Context, _ string, _ auth.OAuthProfile) (auth.User, error) {
	return auth.User{}, nil
}

func (f *fakeAuthStore) GetUser(_ context.Context, id uuid.UUID) (auth.User, error) {
	for _, u := range f.users {
		if u.ID == id {
			return u, nil
		}
	}
	return auth.User{}, auth.ErrNotFound
}

func (f *fakeAuthStore) ListUsers(_ context.Context) ([]auth.User, error) { return nil, nil }

func (f *fakeAuthStore) UpdateUserRole(_ context.Context, id uuid.UUID, role string) (auth.User, error) {
	for i := range f.users {
		if f.users[i].ID == id {
			f.users[i].Role = role
			return f.users[i], nil
		}
	}
	return auth.User{}, auth.ErrNotFound
}

func (f *fakeAuthStore) CreateSession(_ context.Context, session auth.Session) error {
	f.sessions[session.TokenHash] = session
	return nil
}

func (f *fakeAuthStore) SessionUser(_ context.Context, tokenHash string) (auth.Session, auth.User, error) {
	sess, ok := f.sessions[tokenHash]
	if !ok || sess.RevokedAt != nil || !sess.ExpiresAt.After(time.Now()) {
		return auth.Session{}, auth.User{}, auth.ErrNotFound
	}
	for _, u := range f.users {
		if u.ID == sess.UserID {
			return sess, u, nil
		}
	}
	return auth.Session{}, auth.User{}, auth.ErrNotFound
}

func (f *fakeAuthStore) RevokeSession(_ context.Context, tokenHash string) error {
	if sess, ok := f.sessions[tokenHash]; ok && sess.RevokedAt == nil {
		now := time.Now().UTC()
		sess.RevokedAt = &now
		f.sessions[tokenHash] = sess
	}
	return nil
}

func (f *fakeAuthStore) ServiceTokenByHash(_ context.Context, tokenHash string) (auth.ServiceToken, error) {
	t, ok := f.tokens[tokenHash]
	if !ok || t.RevokedAt != nil {
		return auth.ServiceToken{}, auth.ErrNotFound
	}
	return t, nil
}

// seedAuthUser stores an allowed user and a live session cookie for it.
func seedAuthUser(store *fakeAuthStore, login, role, token string) auth.User {
	user := auth.User{ID: uuid.New(), Provider: "github", Login: login, Role: role, IsAllowed: true}
	store.users = append(store.users, user)
	store.sessions[auth.HashToken(token)] = auth.Session{
		ID:        uuid.New(),
		UserID:    user.ID,
		TokenHash: auth.HashToken(token),
		CreatedAt: time.Now().UTC().Add(-time.Hour),
		ExpiresAt: time.Now().UTC().Add(24 * time.Hour),
	}
	return user
}
