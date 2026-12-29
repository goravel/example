package feature

import (
	"fmt"
	"sync"
	"testing"

	contractsqueue "github.com/goravel/framework/contracts/queue"
	frameworkerrors "github.com/goravel/framework/errors"
	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"

	"goravel/app/facades"
	"goravel/app/jobs"
	"goravel/tests"
)

// QueuePopTestSuite covers framework#1669: the database queue driver pops
// each job once with a conditional update, so concurrent workers never
// receive the same job.
type QueuePopTestSuite struct {
	suite.Suite
	tests.TestCase
}

func TestQueuePopTestSuite(t *testing.T) {
	suite.Run(t, &QueuePopTestSuite{})
}

func TestQueuePopDockerDrivers(t *testing.T) {
	for _, connection := range []string{"postgres", "mysql"} {
		t.Run(connection, func(t *testing.T) {
			if connection == "postgres" {
				t.Skip("framework#1670 fixes the expired reservation filter on PostgreSQL")
			}

			database, err := facades.Testing().Docker().Database(connection)
			require.NoError(t, err)
			require.NoError(t, database.Build())
			defer func() { require.NoError(t, database.Shutdown()) }()
			require.NoError(t, database.Ready())

			scope, err := tests.OverrideConfig(map[string]any{
				"database.default": connection,
				"database.connections." + connection + ".port": database.Config().Port,
				"queue.connections.database.connection":        connection,
				"app.disabled_runners":                         []string{"goravel:queue", "app:queue:database", "app:queue:test"},
			})
			require.NoError(t, err)
			defer func() { require.NoError(t, scope.Restore()) }()

			suite.Run(t, &QueuePopTestSuite{})
		})
	}
}

func (s *QueuePopTestSuite) SetupSuite() {
	scope, err := tests.OverrideConfig(map[string]any{
		"app.disabled_runners": []string{"goravel:queue", "app:queue:database", "app:queue:test"},
		// SQLite must wait for the write lock so concurrent Pop calls do not fail.
		"database.connections.sqlite.dsn": "file:" + facades.Config().GetString("database.connections.sqlite.database") + "?_txlock=immediate&_pragma=busy_timeout(5000)",
	})
	s.T().Cleanup(func() { s.NoError(scope.Restore()) })
	s.Require().NoError(err)
}

func (s *QueuePopTestSuite) SetupTest() {
	s.RefreshDatabase()
}

func (s *QueuePopTestSuite) dispatch(arg string) {
	s.NoError(facades.Queue().Job(&jobs.Test{}, []contractsqueue.Arg{
		{Type: "string", Value: arg},
	}).OnConnection("database").OnQueue("default").Dispatch())
}

func (s *QueuePopTestSuite) pendingJobs() int64 {
	count, err := facades.DB().Table("jobs").Count()
	s.Require().NoError(err)

	return count
}

func (s *QueuePopTestSuite) TestPopOnce() {
	s.dispatch("single")

	driver, err := facades.Queue().Connection("database")
	s.Require().NoError(err)

	job, err := driver.Pop("default")
	s.Require().NoError(err)
	s.Equal(1, job.Attempts())
	s.Equal([]contractsqueue.Arg{{Type: "string", Value: "single"}}, job.Task().Args)

	_, err = driver.Pop("default")
	s.ErrorIs(err, frameworkerrors.QueueDriverNoJobFound.Args("default"))
}

func (s *QueuePopTestSuite) TestConcurrentPopEachJobOnce() {
	const (
		jobCount = 50
		workers  = 4
	)

	wantPops := make(map[string]int, jobCount)
	wantAttempts := make(map[string]int, jobCount)
	for i := 0; i < jobCount; i++ {
		arg := fmt.Sprintf("report-%d", i)
		wantPops[arg] = 1
		wantAttempts[arg] = 1
		s.dispatch(arg)
	}

	driver, err := facades.Queue().Connection("database")
	s.Require().NoError(err)

	var (
		wg       sync.WaitGroup
		mu       sync.Mutex
		popped   = make(map[string]int, jobCount)
		attempts = make(map[string]int, jobCount)
		errs     []error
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
				attempts[arg] = job.Attempts()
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
	s.Equal(wantPops, popped)
	s.Equal(wantAttempts, attempts)
	s.Zero(s.pendingJobs())
}
