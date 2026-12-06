// Package tasks enqueues the watch list check as a Cloud Tasks task. The cron
// route answers before the run starts; the task calls the check route back, so
// the run happens inside a request and the service keeps cpu_idle=true (no CPU
// allocated outside a request, no idle instance cost).
package tasks

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	cloudtasks "cloud.google.com/go/cloudtasks/apiv2"
	"cloud.google.com/go/cloudtasks/apiv2/cloudtaskspb"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

const (
	// Queue is the queue that dispatches the check. It is a code constant, not
	// an environment variable: one queue, one purpose. The Terraform local
	// watch_items_queue in infra/terraform/tasks.tf must match it.
	Queue = "b-prices-default-queue"

	// CheckTaskName is fixed on purpose: Cloud Tasks deduplicates a task name
	// for about 1 hour, so a double trigger (scheduler retry, manual call)
	// within that window cannot start a second run.
	CheckTaskName = "watch-items-check"

	// CheckPath is the route the task calls.
	CheckPath = "/v1/watch-items/check"

	// ServiceAccountID is the service account that signs the OIDC token of the
	// task. The Cloud Run service grants it roles/run.invoker.
	ServiceAccountID = "back-prices-tasks-sa"
)

// ErrAlreadyScheduled means a run is already queued (Cloud Tasks deduplicated
// the task name). The trigger succeeded: there is nothing else to do.
var ErrAlreadyScheduled = errors.New("check already scheduled")

// Enqueuer is the slice of Cloud Tasks the cron handler needs.
type Enqueuer interface {
	EnqueueCheck(ctx context.Context) error
	Close() error
}

// Config is what the enqueuer needs from the environment.
type Config struct {
	ProjectID  string
	Location   string
	ServiceURL string
}

// Client enqueues the check in the real queue.
type Client struct {
	client         *cloudtasks.Client
	queuePath      string
	serviceURL     string
	serviceAccount string
}

func NewClient(ctx context.Context, cfg Config) (*Client, error) {
	client, err := cloudtasks.NewClient(ctx)
	if err != nil {
		return nil, fmt.Errorf("creating the cloud tasks client: %w", err)
	}

	return &Client{
		client:         client,
		queuePath:      fmt.Sprintf("projects/%s/locations/%s/queues/%s", cfg.ProjectID, cfg.Location, Queue),
		serviceURL:     cfg.ServiceURL,
		serviceAccount: fmt.Sprintf("%s@%s.iam.gserviceaccount.com", ServiceAccountID, cfg.ProjectID),
	}, nil
}

func (c *Client) EnqueueCheck(ctx context.Context) error {
	_, err := c.client.CreateTask(ctx, &cloudtaskspb.CreateTaskRequest{
		Parent: c.queuePath,
		Task: &cloudtaskspb.Task{
			Name: c.queuePath + "/tasks/" + CheckTaskName,
			MessageType: &cloudtaskspb.Task_HttpRequest{
				HttpRequest: &cloudtaskspb.HttpRequest{
					HttpMethod: cloudtaskspb.HttpMethod_POST,
					Url:        c.serviceURL + CheckPath,
					Headers:    map[string]string{"Content-Type": "application/json"},
					AuthorizationHeader: &cloudtaskspb.HttpRequest_OidcToken{
						OidcToken: &cloudtaskspb.OidcToken{
							ServiceAccountEmail: c.serviceAccount,
							// The audience is the service URL, without the path.
							Audience: c.serviceURL,
						},
					},
				},
			},
		},
	})

	switch status.Code(err) {
	case codes.OK:
		return nil
	case codes.AlreadyExists:
		return ErrAlreadyScheduled
	default:
		return err
	}
}

func (c *Client) Close() error {
	return c.client.Close()
}

// LogEnqueuer is used outside production: it only logs the trigger, so a local
// run never enqueues a task that would hit production.
type LogEnqueuer struct{}

func (l *LogEnqueuer) EnqueueCheck(_ context.Context) error {
	slog.Info("cloud tasks enqueue (log mode)", "queue", Queue, "task", CheckTaskName, "path", CheckPath)
	return nil
}

func (l *LogEnqueuer) Close() error {
	return nil
}
