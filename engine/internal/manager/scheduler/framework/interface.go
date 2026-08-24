package framework

import (
	"context"
	"sync"

	appsv1alpha1 "github.com/fize/kumquat/engine/pkg/apis/apps/v1alpha1"
	clusterv1alpha1 "github.com/fize/kumquat/engine/pkg/apis/storage/v1alpha1"
)

type CycleState struct {
	mx      sync.RWMutex
	storage map[string]interface{}
}

func NewCycleState() *CycleState {
	return &CycleState{
		storage: make(map[string]interface{}),
	}
}

func (c *CycleState) Read(key string) (interface{}, bool) {
	c.mx.RLock()
	defer c.mx.RUnlock()
	v, ok := c.storage[key]
	return v, ok
}

func (c *CycleState) Write(key string, val interface{}) {
	c.mx.Lock()
	defer c.mx.Unlock()
	c.storage[key] = val
}

func (c *CycleState) Delete(key string) {
	c.mx.Lock()
	defer c.mx.Unlock()
	delete(c.storage, key)
}

type Status struct {
	Code    int
	Message string
}

const (
	Success int = iota
	Error
	Unschedulable
)

func NewStatus(code int, msg string) *Status {
	return &Status{
		Code:    code,
		Message: msg,
	}
}

func (s *Status) IsSuccess() bool {
	return s.Code == Success
}

func (s *Status) IsUnschedulable() bool {
	return s.Code == Unschedulable
}

func (s *Status) IsError() bool {
	return s.Code == Error
}

type Plugin interface {
	Name() string
}

type FilterPlugin interface {
	Plugin
	Filter(ctx context.Context, state *CycleState, app *appsv1alpha1.Application, cluster *clusterv1alpha1.ManagedCluster) *Status
}

type ScorePlugin interface {
	Plugin
	Score(ctx context.Context, state *CycleState, app *appsv1alpha1.Application, cluster *clusterv1alpha1.ManagedCluster) (int64, *Status)
	ScoreExtensions() ScoreExtensions
}

type ScoreExtensions interface {
	NormalizeScore(ctx context.Context, state *CycleState, app *appsv1alpha1.Application, scores map[string]int64) *Status
}

type Framework interface {
	RunFilterPlugins(ctx context.Context, state *CycleState, app *appsv1alpha1.Application, cluster *clusterv1alpha1.ManagedCluster) *Status
	RunScorePlugins(ctx context.Context, state *CycleState, app *appsv1alpha1.Application, clusters []*clusterv1alpha1.ManagedCluster) (map[string]int64, *Status)
}
