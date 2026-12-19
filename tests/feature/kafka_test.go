package feature

import (
	"reflect"
	"testing"
	"time"

	contractsqueue "github.com/goravel/framework/contracts/queue"
	"github.com/goravel/framework/queue/utils"
	"github.com/goravel/framework/support/env"
	"github.com/goravel/kafka"
	"github.com/stretchr/testify/suite"

	"goravel/app/facades"
	"goravel/app/jobs"
	"goravel/tests"
)

type KafkaTestSuite struct {
	suite.Suite
	tests.TestCase
	worker contractsqueue.Worker
}

func TestKafkaTestSuite(t *testing.T) {
	if env.IsWindows() {
		t.Skip("Skipping tests of using docker")
	}

	suite.Run(t, &KafkaTestSuite{})
}

func (s *KafkaTestSuite) SetupSuite() {
	docker, err := kafka.NewDocker(facades.Config(), facades.Process(), "kafka")
	s.Require().NoError(err)
	s.Require().NoError(docker.Build())
	s.T().Cleanup(func() {
		s.NoError(docker.Shutdown())
	})
	s.Require().NoError(docker.Ready())

	s.worker = facades.Queue().Worker(contractsqueue.Args{
		Connection: "kafka",
		Queue:      "test",
		Concurrent: 1,
	})
	s.T().Cleanup(func() {
		s.NoError(s.worker.Shutdown())
	})

	go func() {
		if err := s.worker.Run(); err != nil {
			facades.Log().Errorf("Queue run error: %v", err)
		}
	}()
}

func (s *KafkaTestSuite) SetupTest() {
	jobs.TestResultMu.Lock()
	jobs.TestResult = nil
	jobs.TestResultMu.Unlock()

	jobs.TestErrResultMu.Lock()
	jobs.TestErrResult = nil
	jobs.TestErrResultMu.Unlock()

	jobs.ResetTestRetryable()
}

func (s *KafkaTestSuite) TearDownTest() {
	_, err := facades.DB().Table("failed_jobs").
		Where("connection", "kafka").
		Where("queue", "test").
		Delete()
	s.NoError(err)
}

func (s *KafkaTestSuite) TestDispatch() {
	s.Require().NoError(facades.Queue().Job(&jobs.Test{}, kafkaQueueArgs()).
		OnConnection("kafka").
		OnQueue("test").
		Dispatch())

	s.Require().Eventually(func() bool {
		return len(testResultSnapshot()) > 0
	}, 30*time.Second, 100*time.Millisecond)

	s.Equal(utils.ConvertArgs(testQueueArgs), testResultSnapshot())
}

func (s *KafkaTestSuite) TestDispatchWithDelay() {
	start := time.Now()

	s.Require().NoError(facades.Queue().Job(&jobs.Test{}, kafkaQueueArgs()).
		OnConnection("kafka").
		OnQueue("test").
		Delay(time.Now().Add(3 * time.Second)).
		Dispatch())

	s.Require().Eventually(func() bool {
		return len(testResultSnapshot()) > 0
	}, 30*time.Second, 100*time.Millisecond)

	s.GreaterOrEqual(time.Since(start), 1500*time.Millisecond)
	s.Equal(utils.ConvertArgs(testQueueArgs), testResultSnapshot())
}

func (s *KafkaTestSuite) TestDispatchChain() {
	s.Require().NoError(facades.Queue().Chain([]contractsqueue.ChainJob{
		{
			Job:  &jobs.Test{},
			Args: kafkaQueueArgs(),
		},
		{
			Job:  &jobs.Test{},
			Args: kafkaQueueArgs(),
		},
	}).OnConnection("kafka").OnQueue("test").Dispatch())

	var expected []any
	for i := 0; i < 2; i++ {
		expected = append(expected, utils.ConvertArgs(testQueueArgs)...)
	}

	s.Require().Eventually(func() bool {
		return len(testResultSnapshot()) == len(expected)
	}, 30*time.Second, 100*time.Millisecond)

	s.Equal(expected, testResultSnapshot())
}

func (s *KafkaTestSuite) TestFailedJobAndRetry() {
	s.Require().NoError(facades.Queue().Job(&jobs.TestErr{}, []contractsqueue.Arg{
		{
			Type:  "string",
			Value: "test",
		},
	}).OnConnection("kafka").OnQueue("test").Dispatch())

	s.Require().Eventually(func() bool {
		return len(testErrResultSnapshot()) == 1
	}, 30*time.Second, 100*time.Millisecond)

	s.Equal([]any{"test"}, testErrResultSnapshot())

	var failedJobs []contractsqueue.FailedJob
	s.Require().Eventually(func() bool {
		var err error
		failedJobs, err = facades.Queue().Failer().Get("kafka", "test", nil)
		return err == nil && len(failedJobs) == 1
	}, 10*time.Second, 100*time.Millisecond)
	s.Equal("test", failedJobs[0].Queue())
	s.Equal("kafka", failedJobs[0].Connection())
	s.Equal((&jobs.TestErr{}).Signature(), failedJobs[0].Signature())
	s.NotEmpty(failedJobs[0].UUID())

	s.Require().NoError(facades.Artisan().Call("queue:retry " + failedJobs[0].UUID()))

	s.Require().Eventually(func() bool {
		return len(testErrResultSnapshot()) == 2
	}, 30*time.Second, 100*time.Millisecond)

	s.Equal([]any{"test", "test"}, testErrResultSnapshot())

	s.Require().Eventually(func() bool {
		failedJobs, err := facades.Queue().Failer().Get("kafka", "test", nil)
		return err == nil && len(failedJobs) == 1
	}, 10*time.Second, 100*time.Millisecond)
}

func (s *KafkaTestSuite) TestReleaseBasedRetry() {
	s.Require().NoError(facades.Queue().Job(jobs.NewTestRetryable(2), []contractsqueue.Arg{
		{
			Type:  "string",
			Value: "retryable",
		},
	}).OnConnection("kafka").OnQueue("test").Dispatch())

	s.Require().Eventually(func() bool {
		return jobs.TestRetryableResultLen() >= 3
	}, 30*time.Second, 100*time.Millisecond)

	s.Equal([]any{"retryable", "retryable", "retryable"}, jobs.TestRetryableResult)
}

func (s *KafkaTestSuite) TestReleaseBasedRetryExhausted() {
	jobs.TestRetryableNeverSucceed = true

	s.Require().NoError(facades.Queue().Job(jobs.NewTestRetryable(2), []contractsqueue.Arg{
		{
			Type:  "string",
			Value: "exhausted",
		},
	}).OnConnection("kafka").OnQueue("test").Dispatch())

	var failedJobs []contractsqueue.FailedJob
	s.Require().Eventually(func() bool {
		var err error
		failedJobs, err = facades.Queue().Failer().Get("kafka", "test", nil)
		return err == nil && len(failedJobs) == 1
	}, 30*time.Second, 100*time.Millisecond)
	s.Equal((&jobs.TestRetryable{}).Signature(), failedJobs[0].Signature())

	s.Require().Eventually(func() bool {
		return jobs.TestRetryableResultLen() >= 3
	}, 10*time.Second, 100*time.Millisecond)
	s.Equal([]any{"exhausted", "exhausted", "exhausted"}, jobs.TestRetryableResult)
}

func kafkaQueueArgs() []contractsqueue.Arg {
	args := make([]contractsqueue.Arg, len(testQueueArgs))
	for i, arg := range testQueueArgs {
		args[i] = arg
		value := reflect.ValueOf(arg.Value)
		if value.Kind() == reflect.Slice {
			cloned := reflect.MakeSlice(value.Type(), value.Len(), value.Len())
			reflect.Copy(cloned, value)
			args[i].Value = cloned.Interface()
		}
	}

	return args
}

func testResultSnapshot() []any {
	jobs.TestResultMu.Lock()
	defer jobs.TestResultMu.Unlock()

	return append([]any(nil), jobs.TestResult...)
}

func testErrResultSnapshot() []any {
	jobs.TestErrResultMu.Lock()
	defer jobs.TestErrResultMu.Unlock()

	return append([]any(nil), jobs.TestErrResult...)
}
