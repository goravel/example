package kafka

import (
	"context"
	"strconv"
	"time"

	contractsfoundation "github.com/goravel/framework/contracts/foundation"
	contractsqueue "github.com/goravel/framework/contracts/queue"
	"github.com/goravel/framework/queue/utils"
	"github.com/twmb/franz-go/pkg/kgo"
)

const attemptsHeaderKey = "X-Attempts"

type ReservedJob struct {
	client   *kgo.Client
	record   *kgo.Record
	task     contractsqueue.Task
	attempts int
}

func NewReservedJob(client *kgo.Client, record *kgo.Record, jobStorer contractsqueue.JobStorer, json contractsfoundation.Json) (*ReservedJob, error) {
	task, err := utils.JsonToTask(string(record.Value), jobStorer, json)
	if err != nil {
		return nil, err
	}

	return &ReservedJob{
		client:   client,
		record:   record,
		task:     task,
		attempts: parseAttempts(record),
	}, nil
}

func (r *ReservedJob) Attempts() int {
	return r.attempts
}

func (r *ReservedJob) Delete() error {
	return r.client.CommitRecords(context.Background(), r.record)
}

func (r *ReservedJob) Release(delay time.Duration) error {
	headers := make([]kgo.RecordHeader, 0, len(r.record.Headers)+2)
	for _, h := range r.record.Headers {
		if h.Key != attemptsHeaderKey && h.Key != delayHeaderKey {
			headers = append(headers, h)
		}
	}
	headers = append(headers, kgo.RecordHeader{
		Key:   attemptsHeaderKey,
		Value: []byte(strconv.Itoa(r.attempts + 1)),
	})

	topic := r.record.Topic
	if delay > 0 {
		topic = r.record.Topic + "_delayed"
		headers = append(headers, kgo.RecordHeader{
			Key:   delayHeaderKey,
			Value: []byte(strconv.FormatInt(time.Now().Add(delay).UnixMilli(), 10)),
		})
	}

	record := &kgo.Record{
		Topic:   topic,
		Key:     r.record.Key,
		Value:   r.record.Value,
		Headers: headers,
	}
	if err := r.client.ProduceSync(context.Background(), record).FirstErr(); err != nil {
		return err
	}

	return r.Delete()
}

func (r *ReservedJob) Task() contractsqueue.Task {
	return r.task
}

func parseAttempts(record *kgo.Record) int {
	for _, h := range record.Headers {
		if h.Key == attemptsHeaderKey {
			attempts, err := strconv.Atoi(string(h.Value))
			if err == nil && attempts > 0 {
				return attempts
			}
		}
	}

	return 1
}
