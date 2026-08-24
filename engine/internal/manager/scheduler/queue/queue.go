package queue

import (
	"fmt"
	"sync"
	"time"

	"k8s.io/client-go/util/workqueue"

	appsv1alpha1 "github.com/fize/kumquat/engine/pkg/apis/apps/v1alpha1"
)

const (
	DefaultUnschedulableDelay = 5 * time.Minute
)

type schedulingQueue struct {
	queue   workqueue.RateLimitingInterface
	activeQ map[string]*QueuedApplicationInfo
	mx      sync.RWMutex
}

func NewSchedulingQueue() SchedulingQueue {
	return &schedulingQueue{
		queue:   workqueue.NewNamedRateLimitingQueue(workqueue.DefaultControllerRateLimiter(), "scheduler"),
		activeQ: make(map[string]*QueuedApplicationInfo),
	}
}

func (q *schedulingQueue) Add(app *appsv1alpha1.Application) {
	q.mx.Lock()
	defer q.mx.Unlock()

	key := appKey(app)
	if _, exists := q.activeQ[key]; !exists {
		q.activeQ[key] = &QueuedApplicationInfo{
			Application: app,
			Attempts:    0,
		}
		q.queue.Add(key)
	}
}

func (q *schedulingQueue) AddUnschedulableIfNotPresent(app *appsv1alpha1.Application, pInfo *QueuedApplicationInfo) error {
	q.mx.Lock()
	defer q.mx.Unlock()

	key := appKey(app)
	if _, exists := q.activeQ[key]; !exists {
		if pInfo != nil {
			pInfo.Attempts++
		}
		q.activeQ[key] = pInfo
		q.queue.AddRateLimited(key)
	}
	return nil
}

func (q *schedulingQueue) Pop() (*appsv1alpha1.Application, error) {
	item, shutdown := q.queue.Get()
	if shutdown {
		return nil, fmt.Errorf("queue is shut down")
	}

	key, ok := item.(string)
	if !ok {
		q.queue.Done(item)
		return nil, fmt.Errorf("expected string key, got %T", item)
	}

	q.mx.RLock()
	pInfo, exists := q.activeQ[key]
	q.mx.RUnlock()

	if !exists || pInfo == nil || pInfo.Application == nil {
		q.queue.Done(item)
		return nil, fmt.Errorf("application not found in activeQ: %s", key)
	}

	return pInfo.Application, nil
}

func (q *schedulingQueue) Done(app *appsv1alpha1.Application) {
	key := appKey(app)
	q.queue.Done(key)
}

func (q *schedulingQueue) Forget(app *appsv1alpha1.Application) {
	key := appKey(app)
	q.queue.Forget(key)

	q.mx.Lock()
	delete(q.activeQ, key)
	q.mx.Unlock()
}

func (q *schedulingQueue) Requeue(app *appsv1alpha1.Application) {
	key := appKey(app)
	q.queue.AddRateLimited(key)
}

func (q *schedulingQueue) RequeueAfter(app *appsv1alpha1.Application, delay interface{}) {
	key := appKey(app)
	d, ok := delay.(time.Duration)
	if !ok {
		d = DefaultUnschedulableDelay
	}
	q.queue.AddAfter(key, d)
}

func (q *schedulingQueue) Update(oldApp, newApp *appsv1alpha1.Application) {
	q.mx.Lock()
	defer q.mx.Unlock()

	oldKey := appKey(oldApp)
	newKey := appKey(newApp)

	if oldKey != newKey {
		delete(q.activeQ, oldKey)
	}

	if pInfo, exists := q.activeQ[newKey]; exists {
		pInfo.Application = newApp
	} else {
		q.activeQ[newKey] = &QueuedApplicationInfo{
			Application: newApp,
			Attempts:    0,
		}
		q.queue.Add(newKey)
	}
}

func (q *schedulingQueue) Delete(app *appsv1alpha1.Application) {
	q.mx.Lock()
	defer q.mx.Unlock()

	key := appKey(app)
	delete(q.activeQ, key)
	// Deleted items cannot be removed from workqueue directly, but will be skipped when popped.
}

func (q *schedulingQueue) Len() int {
	return q.queue.Len()
}

func (q *schedulingQueue) Run() {
}

func (q *schedulingQueue) Close() {
	q.queue.ShutDown()
}

func appKey(app *appsv1alpha1.Application) string {
	return fmt.Sprintf("%s/%s", app.Namespace, app.Name)
}
