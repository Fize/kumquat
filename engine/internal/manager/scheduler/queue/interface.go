package queue

import (
	appsv1alpha1 "github.com/fize/kumquat/engine/pkg/apis/apps/v1alpha1"
)

type SchedulingQueue interface {
	Add(app *appsv1alpha1.Application)
	AddUnschedulableIfNotPresent(app *appsv1alpha1.Application, pInfo *QueuedApplicationInfo) error
	Pop() (*appsv1alpha1.Application, error)
	Done(app *appsv1alpha1.Application)
	Forget(app *appsv1alpha1.Application)
	Requeue(app *appsv1alpha1.Application)
	RequeueAfter(app *appsv1alpha1.Application, delay interface{})
	Update(oldApp, newApp *appsv1alpha1.Application)
	Delete(app *appsv1alpha1.Application)
	Len() int
	Run()
	Close()
}

type QueuedApplicationInfo struct {
	Application *appsv1alpha1.Application
	Attempts    int
}
