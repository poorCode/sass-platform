package projects

import (
	"time"

	"github.com/poorCode/sass-platform/backend/console-api/internal/projects"
	"github.com/poorCode/sass-platform/backend/console-api/internal/types"
)

func projectItemFromView(p *projects.Project) *types.ProjectItem {
	item := types.ProjectItem{
		ID:        p.ID,
		Name:      p.Name,
		Status:    p.Status,
		CreatedAt: p.CreatedAt.UTC().Format(time.RFC3339),
		UpdatedAt: p.UpdatedAt.UTC().Format(time.RFC3339),
	}
	if p.ArchivedAt != nil {
		s := p.ArchivedAt.UTC().Format(time.RFC3339)
		item.ArchivedAt = &s
	}
	return &item
}

func projectListResp(page *projects.ProjectPage) *types.ProjectListResp {
	items := make([]types.ProjectItem, len(page.Items))
	for i := range page.Items {
		items[i] = *projectItemFromView(&page.Items[i])
	}
	return &types.ProjectListResp{Items: items, NextCursor: page.NextCursor}
}
