package service

import (
	"context"
	"testing"

	apperr "github.com/fize/kumquat/apiserver/pkg/errors"
	"github.com/fize/kumquat/apiserver/pkg/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// createTestProjectDirect inserts portable real-MySQL fixture data.
func createTestProjectDirect(t *testing.T, db *gorm.DB, name string, moduleID uint) {
	t.Helper()
	err := db.Omit("config").Create(&model.Project{PublicID: model.NewPublicID("project"), Name: name, ModuleID: moduleID}).Error
	require.NoError(t, err)
}

func TestProjectService_List_Empty(t *testing.T) {
	db := setupTestDB(t)
	svc := newProjectServiceFromDB(db)

	projects, total, err := svc.List(context.Background(), 1, 10)
	require.NoError(t, err)
	assert.Empty(t, projects)
	assert.Equal(t, int64(0), total)
}

func TestProjectService_Create_ModuleNotFound(t *testing.T) {
	db := setupTestDB(t)
	svc := newProjectServiceFromDB(db)

	_, err := svc.Create(context.Background(), "test-proj", 999, nil)
	assertAppErrCode(t, err, 1201) // CodeModuleNotFound
}

func TestProjectService_GetByID_NotFound(t *testing.T) {
	db := setupTestDB(t)
	svc := newProjectServiceFromDB(db)

	_, err := svc.GetByID(context.Background(), 999)
	assertAppErrCode(t, err, 1301) // CodeProjectNotFound
}

func TestProjectService_Update_NotFound(t *testing.T) {
	db := setupTestDB(t)
	svc := newProjectServiceFromDB(db)

	_, err := svc.Update(context.Background(), 999, "name", nil)
	assertAppErrCode(t, err, 1301)
}

func TestProjectService_Delete_NotFound(t *testing.T) {
	db := setupTestDB(t)
	svc := newProjectServiceFromDB(db)

	err := svc.Delete(context.Background(), 999)
	assertAppErrCode(t, err, 1301)
}

func TestProjectService_GetByID_Success(t *testing.T) {
	db := setupTestDB(t)
	mod := createTestModule(t, db, "mod", nil, 0)
	createTestProjectDirect(t, db, "proj-1", mod.ID)

	svc := newProjectServiceFromDB(db)
	result, err := svc.GetByID(context.Background(), 1)
	require.NoError(t, err)
	assert.Equal(t, "proj-1", result.Name)
}

func TestProjectService_List_WithProjects(t *testing.T) {
	db := setupTestDB(t)
	mod := createTestModule(t, db, "mod", nil, 0)
	createTestProjectDirect(t, db, "proj-1", mod.ID)
	createTestProjectDirect(t, db, "proj-2", mod.ID)

	svc := newProjectServiceFromDB(db)
	projects, total, err := svc.List(context.Background(), 1, 10)
	require.NoError(t, err)
	assert.Equal(t, int64(2), total)
	assert.Len(t, projects, 2)
}

func TestProjectService_Delete_Success(t *testing.T) {
	db := setupTestDB(t)
	mod := createTestModule(t, db, "mod", nil, 0)
	createTestProjectDirect(t, db, "to-delete", mod.ID)

	svc := newProjectServiceFromDB(db)
	err := svc.Delete(context.Background(), 1)
	require.NoError(t, err)

	_, err = svc.GetByID(context.Background(), 1)
	assertAppErrCode(t, err, 1301)
}

func TestProjectService_ListScopedCoversSubModules(t *testing.T) {
	db := setupTestDB(t)
	root := createTestModule(t, db, "root", nil, 0)
	child := createTestModule(t, db, "child", &root.ID, 0)
	leaf := createTestModule(t, db, "leaf", &child.ID, 0)
	other := createTestModule(t, db, "other", nil, 1)
	createTestProjectDirect(t, db, "root-proj", root.ID)
	createTestProjectDirect(t, db, "leaf-proj", leaf.ID)
	createTestProjectDirect(t, db, "other-proj", other.ID)

	svc := newProjectServiceFromDB(db)
	names := func(moduleID string) []string {
		projects, total, err := svc.ListScoped(context.Background(), moduleID, 1, 10)
		require.NoError(t, err)
		out := make([]string, 0, len(projects))
		for _, p := range projects {
			out = append(out, p.Name)
		}
		assert.Equal(t, int64(len(out)), total)
		return out
	}
	assert.ElementsMatch(t, []string{"root-proj", "leaf-proj"}, names(root.PublicID))
	assert.ElementsMatch(t, []string{"leaf-proj"}, names(child.PublicID))
	assert.ElementsMatch(t, []string{"other-proj"}, names(other.PublicID))

	_, _, err := svc.ListScoped(context.Background(), "module_missing", 1, 10)
	assertAppErrCode(t, err, apperr.CodeModuleNotFound)
}

func TestProjectService_UpdateRejectsModuleTransfer(t *testing.T) {
	db := setupTestDB(t)
	svc := newProjectServiceFromDB(db)
	m1 := createTestModule(t, db, "m1", nil, 0)
	m2 := createTestModule(t, db, "m2", nil, 0)
	p := model.Project{Name: "p", ModuleID: m1.ID}
	require.NoError(t, db.Omit("config").Create(&p).Error)
	_, err := svc.UpdateWithModule(context.Background(), p.ID, "p", m2.ID, nil)
	assertAppErrCode(t, err, apperr.CodeConflict)
}
