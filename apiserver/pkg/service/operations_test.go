package service

import (
	"testing"
)

func TestListOperationsOfTheCaller(t *testing.T) {
	f := newActionFixture(t, (&fakeEngine{}).funcs())
	_, all, err := f.gateway.ListOperations(f.ctx, OperationFilter{}, 1, 20)
	requireNoError(t, err)
	_, mine, err := f.gateway.ListOperations(f.ctx, OperationFilter{Mine: true}, 1, 20)
	requireNoError(t, err)
	if all == 0 || mine != all {
		t.Fatalf("the submitter sees %d of their own out of %d", mine, all)
	}
	p := principalFrom(f.ctx)
	p.UserID++
	other := ContextWithPrincipal(f.ctx, p)
	_, theirs, err := f.gateway.ListOperations(other, OperationFilter{Mine: true}, 1, 20)
	requireNoError(t, err)
	_, visible, err := f.gateway.ListOperations(other, OperationFilter{}, 1, 20)
	requireNoError(t, err)
	if theirs != 0 || visible != all {
		t.Errorf("another admin: %d of their own, %d visible; want 0 and %d", theirs, visible, all)
	}
}
