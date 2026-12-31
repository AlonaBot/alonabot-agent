package api

import (
	"context"
	"net/http"

	"github.com/AlonaBot/AlonaBot/sdk"
	"github.com/AlonaBot/AlonaBot/sdk/errcode"
	"github.com/AlonaBot/alonabot-agent/internal/tasks"
)

type taskAdministration interface {
	ListAll(context.Context) ([]tasks.ListedTask, error)
	Create(context.Context, tasks.ScheduleInput) (string, error)
	Replace(context.Context, tasks.ScheduleInput) (string, error)
	CancelByKey(context.Context, string) error
}

// RegisterTaskHTTP 绑定管理页的任务操作，列表同时公布表单使用的间隔下限。
func RegisterTaskHTTP(p *sdk.Plugin, runs taskAdministration) {
	const path = pagePrefix + "tasks"
	p.HTTP(http.MethodGet, path).Handle(page(http.StatusOK, func(r *http.Request) (any, error) {
		listed, err := runs.ListAll(r.Context())
		return struct {
			Tasks                  []tasks.ListedTask `json:"tasks"`
			MinimumIntervalSeconds int64              `json:"minimum_interval_seconds"`
		}{listed, tasks.MinimumIntervalSeconds}, err
	}))
	p.HTTP(http.MethodPost, path).Handle(taskWrite(http.StatusCreated, runs.Create))
	p.HTTP(http.MethodPut, path).Handle(taskWrite(http.StatusOK, runs.Replace))
	p.HTTP(http.MethodDelete, path).Handle(page(http.StatusOK, func(r *http.Request) (any, error) {
		key := r.URL.Query().Get("key")
		if key == "" {
			return nil, errcode.InvalidArgument.New("key is required")
		}
		return struct{}{}, runs.CancelByKey(r.Context(), key)
	}))
}

// taskWrite 替换失败仍有新键时，两次撤销都未确认，提示管理员核对列表。
func taskWrite(status int, save func(context.Context, tasks.ScheduleInput) (string, error)) http.HandlerFunc {
	return pageInput(status, func(r *http.Request, input tasks.ScheduleInput) (any, error) {
		key, err := save(r.Context(), input)
		if r.Method == http.MethodPut && err != nil && key != "" {
			return nil, &partialChange{cause: err, key: key, description: "The replacement was created. Both tasks may still run. Check the task list before retrying."}
		}
		return map[string]string{"key": key}, err
	})
}
