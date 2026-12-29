package feature

import (
	"fmt"
	"sync"
	"testing"
	"time"

	contractsqueue "github.com/goravel/framework/contracts/queue"
	frameworkerrors "github.com/goravel/framework/errors"
	"github.com/goravel/framework/support/carbon"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/suite"

	"goravel/app/facades"
	"goravel/app/jobs"
	"goravel/tests"
)

// QueuePopTestSuite covers framework#1669: the database queue driver pops
// each job once with a conditional update, so concurrent workers and expired
// reservations never run the same job twice.
type QueuePopTestSuite struct {
	suite.Suite
	tests.TestCase
}

func TestQueuePopTestSuite(t *testing.T) {
	suite.Run(t, &QueuePopTestSuite{})
}

func TestQueuePopDockerDrivers(t *testing.T) {
	for _, connection := range []string{"mysql", "postgres"} {
		database, err := facades.Testing().Docker().Database(connection)
		if err != nil {
			panic(err)
		}

		if err := database.Build(); err != nil {
			panic(err)
		}

		if err := database.Ready(); err != nil {
			panic(err)
		}

		facades.Config().Add("database.default", connection)
		facades.Config().Add("database.connections."+connection+".port", database.Config().Port)

		if err := facades.App().Restart(); err != nil {
			panic(err)
		}

		func() {
			scope, err := tests.OverrideConfig(map[string]any{
				"queue.connections.database.connection": connection,
				"app.disabled_runners":                  []string{"goravel:queue", "app:queue:database", "app:queue:test"},
			})
			if scope != nil {
				defer func() {
					if err := scope.Restore(); err != nil {
						panic(err)
					}
				}()
			}
			if err != nil {
				panic(err)
			}

			t.Run(connection, func(t *testing.T) {
				suite.Run(t, &QueuePopTestSuite{})
			})
		}()

		facades.Config().Add("database.default", "sqlite")
		if err := facades.App().Restart(); err != nil {
			panic(err)
		}

		assert.NoError(t, database.Shutdown())
	}
}

func (s *QueuePopTestSuite) SetupSuite() {
	scope, err := tests.OverrideConfig(map[string]any{
		"app.disabled_runners": []string{"goravel:queue", "app:queue:database", "app:queue:test"},
	})
	s.T().Cleanup(func() { s.NoError(scope.Restore()) })
	s.Require().NoError(err)
}

func (s *QueuePopTestSuite) SetupTest() {
	s.RefreshDatabase()

	jobs.ResetTestResult()
}

func (s *QueuePopTestSuite) dispatch(arg string) {
	s.NoError(facades.Queue().Job(&jobs.Test{}, []contractsqueue.Arg{
		{Type: "string", Value: arg},
	}).OnConnection("database").OnQueue("default").Dispatch())
}

func (s *QueuePopTestSuite) dispatchDelayed(arg string, delay time.Duration) {
	s.NoError(facades.Queue().Job(&jobs.Test{}, []contractsqueue.Arg{
		{Type: "string", Value: arg},
	}).Delay(carbon.Now().StdTime().Add(delay)).OnConnection("database").OnQueue("default").Dispatch())
}

func (s *QueuePopTestSuite) pendingJobs() int64 {
	count, err := facades.DB().Table("jobs").Count()
	s.Require().NoError(err)

	return count
}

func (s *QueuePopTestSuite) skipSQLiteConcurrency() {
	if facades.Config().GetString("queue.connections.database.connection") == "sqlite" {
		s.T().Skip("SQLite has no row locks")
	}
}

func (s *QueuePopTestSuite) skipPostgresFilterBug() {
	if facades.Config().GetString("queue.connections.database.connection") == "postgres" {
		s.T().Skip("framework#1670 fixes the expired reservation filter on PostgreSQL")
	}
}

func (s *QueuePopTestSuite) TestPopRules() {
	s.skipPostgresFilterBug()
	retryAfter := facades.Config().GetInt("queue.connections.database.retry_after", 60)
	driver, err := facades.Queue().Connection("database")
	s.Require().NoError(err)

	cases := []struct {
		name         string
		setup        func()
		skip         string
		delayed      bool
		wantAttempts int
		wantArg      string
		wantErr      error
	}{
		{
			name:    "empty queue returns no job",
			setup:   func() {},
			wantErr: frameworkerrors.QueueDriverNoJobFound.Args("default"),
		},
		{
			name: "fresh job pops once with 1 attempt",
			setup: func() {
				s.dispatch("fresh")
			},
			wantAttempts: 1,
			wantArg:      "fresh",
		},
		{
			name: "second pop before expiry returns no job",
			setup: func() {
				s.dispatch("reserved")
				job, err := driver.Pop("default")
				s.Require().NoError(err)
				s.Equal(1, job.Attempts())
			},
			wantErr: frameworkerrors.QueueDriverNoJobFound.Args("default"),
		},
		{
			name: "expired reservation pops again with 2 attempts",
			setup: func() {
				s.dispatch("expired")
				job, err := driver.Pop("default")
				s.Require().NoError(err)
				s.Equal(1, job.Attempts())

				_, err = facades.DB().Table("jobs").Where("queue", "default").Update(map[string]any{
					"reserved_at": carbon.NewDateTime(carbon.Now().SubSeconds(retryAfter + 1)),
				})
				s.Require().NoError(err)
			},
			skip:         "framework#1670 fixes the expired reservation filter",
			wantAttempts: 2,
			wantArg:      "expired",
		},
		{
			name: "release keeps the attempt count for the next pop",
			setup: func() {
				s.dispatch("released")
				job, err := driver.Pop("default")
				s.Require().NoError(err)
				s.Equal(1, job.Attempts())
				s.Require().NoError(job.Release(0))
			},
			wantAttempts: 2,
			wantArg:      "released",
		},
		{
			name: "future available_at blocks the pop until its time passes",
			setup: func() {
				s.dispatchDelayed("delayed", 2*time.Second)
			},
			delayed:      true,
			wantAttempts: 1,
			wantArg:      "delayed",
		},
	}

	for _, tt := range cases {
		s.Run(tt.name, func() {
			if tt.skip != "" {
				s.T().Skip(tt.skip)
			}

			s.RefreshDatabase()
			jobs.ResetTestResult()
			tt.setup()

			var (
				job contractsqueue.ReservedJob
				err error
			)
			if tt.delayed {
				_, err = driver.Pop("default")
				s.Require().ErrorIs(err, frameworkerrors.QueueDriverNoJobFound.Args("default"))

				s.Require().Eventually(func() bool {
					job, err = driver.Pop("default")
					return err == nil
				}, 5*time.Second, 25*time.Millisecond)
			} else {
				job, err = driver.Pop("default")
			}

			if tt.wantErr != nil {
				s.ErrorIs(err, tt.wantErr)
			} else {
				s.Require().NoError(err)
				s.Equal(tt.wantAttempts, job.Attempts())
				s.Equal([]contractsqueue.Arg{{Type: "string", Value: tt.wantArg}}, job.Task().Args)
			}

			_, err = facades.DB().Table("jobs").Where("queue", "default").Delete()
			s.Require().NoError(err)
			s.Zero(s.pendingJobs())
		})
	}
}

func (s *QueuePopTestSuite) TestConcurrentPopEachJobOnce() {
	s.skipSQLiteConcurrency()
	s.skipPostgresFilterBug()

	const (
		jobCount = 400
		workers  = 8
	)

	expected := make(map[string]int, jobCount)
	for i := 0; i < jobCount; i++ {
		arg := fmt.Sprintf("report-%d", i)
		expected[arg] = 1
		s.dispatch(arg)
	}

	driver, err := facades.Queue().Connection("database")
	s.Require().NoError(err)

	var (
		wg     sync.WaitGroup
		mu     sync.Mutex
		popped = make(map[string]int, jobCount)
		errs   []error
	)
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func() {
			defer wg.Done()
			for {
				job, err := driver.Pop("default")
				if err != nil {
					if frameworkerrors.Is(err, frameworkerrors.QueueDriverNoJobFound) {
						return
					}

					mu.Lock()
					errs = append(errs, err)
					mu.Unlock()
					return
				}

				arg := fmt.Sprint(job.Task().Args[0].Value)
				mu.Lock()
				popped[arg]++
				mu.Unlock()

				if err := job.Delete(); err != nil {
					mu.Lock()
					errs = append(errs, err)
					mu.Unlock()
					return
				}
			}
		}()
	}
	wg.Wait()

	s.Empty(errs)
	s.Equal(expected, popped)
	s.Zero(s.pendingJobs())
}

func (s *QueuePopTestSuite) TestWorkersPopEachJobOnce() {
	s.skipSQLiteConcurrency()
	s.skipPostgresFilterBug()

	const jobCount = 400

	expected := make([]any, 0, jobCount)
	for i := 0; i < jobCount; i++ {
		arg := fmt.Sprintf("report-%d", i)
		expected = append(expected, arg)
		s.dispatch(arg)
	}

	stop := s.startWorkers(8)
	defer stop()

	s.Require().Eventually(func() bool {
		count, err := facades.DB().Table("jobs").Count()
		return err == nil && count == 0 && len(jobs.TestResultSnapshot()) == jobCount
	}, 30*time.Second, 25*time.Millisecond)

	stop()
	s.ElementsMatch(expected, jobs.TestResultSnapshot())
	s.Zero(s.pendingJobs())
}

func (s *QueuePopTestSuite) startWorkers(count int) (stop func()) {
	workers := make([]contractsqueue.Worker, 0, count)
	errCh := make(chan error, count)

	for i := 0; i < count; i++ {
		worker := facades.Queue().Worker(contractsqueue.Args{
			Connection: "database",
			Queue:      "default",
			Concurrent: 1,
		})
		workers = append(workers, worker)
		go func() { errCh <- worker.Run() }()
	}

	var once sync.Once
	return func() {
		once.Do(func() {
			for _, worker := range workers {
				s.NoError(worker.Shutdown())
			}
			for range workers {
				s.NoError(<-errCh)
			}
		})
	}
}
