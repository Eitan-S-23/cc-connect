package main

import (
	"github.com/chenhg5/cc-connect/config"
	"github.com/chenhg5/cc-connect/core"
	"github.com/chenhg5/cc-connect/internal/providersync"
)

func wireProviderManage(engine *core.Engine, project string) {
	engine.SetProviderSyncFuncs(&core.ProviderSyncCallbacks{
		Pack: func(p core.ProviderConfig) ([]byte, error) {
			return config.EncodeProviderBundle([]config.ProviderConfig{{Name: p.Name, BaseURL: p.BaseURL, APIKey: p.APIKey, Model: p.Model}})
		},
		Import: func(q providersync.Query, match providersync.Match, data []byte) (*core.ProviderImportResult, error) {
			result, err := config.ApplyProviderBundle(project, q.AgentType, match.Revision, q.Count, data, q.Mode == providersync.Replace)
			return providerImportResultToCore(result, err)
		},
		Prepare: func(req core.ProviderEditRequest, salt string) (providersync.Query, error) {
			return config.PrepareProviderSync(project, config.ProviderEditRequest{Name: req.Name, BaseURL: req.BaseURL, APIKey: req.APIKey, ExpectedRevision: req.ExpectedRevision}, salt)
		},
		Inspect: func(query providersync.Query) (*providersync.Match, error) {
			return config.InspectProviderSync(project, query)
		},
		Apply: func(query providersync.Query, match providersync.Match, key string) (*core.ProviderManageResult, error) {
			result, err := config.ApplyProviderSync(project, query, match, key)
			return providerManageResultToCore(result, err)
		},
	})
	engine.SetProviderManageFuncs(func() (*core.ProviderManageSnapshot, error) {
		snapshot, err := config.InspectProjectProviders(project)
		if err != nil {
			return nil, err
		}
		out := &core.ProviderManageSnapshot{ProjectName: snapshot.ProjectName, AgentType: snapshot.AgentType, ActiveProvider: snapshot.ActiveProvider, Revision: snapshot.Revision}
		for _, item := range snapshot.Items {
			out.Items = append(out.Items, core.ProviderManageItem{
				Name: item.Name, BaseURL: item.BaseURL, Model: item.Model, HasAPIKey: item.HasAPIKey,
				Active: item.Active, Shared: item.Shared, LocalOverride: item.LocalOverride,
				OtherProjects: append([]string(nil), item.OtherProjects...),
			})
		}
		return out, nil
	}, func(request core.ProviderEditRequest) (*core.ProviderManageResult, error) {
		result, err := config.EditProjectProvider(project, config.ProviderEditRequest{Name: request.Name, BaseURL: request.BaseURL, APIKey: request.APIKey, ExpectedRevision: request.ExpectedRevision})
		return providerManageResultToCore(result, err)
	}, func(names []string, revision string) (*core.ProviderManageResult, error) {
		result, err := config.DeleteProjectProviders(project, names, revision)
		return providerManageResultToCore(result, err)
	})
}

func providerManageResultToCore(result *config.ProviderManageResult, err error) (*core.ProviderManageResult, error) {
	if err != nil {
		return nil, err
	}
	out := &core.ProviderManageResult{
		ActiveProvider: result.ActiveProvider, EditedName: result.EditedName,
		CreatedLocalOverride: result.CreatedLocalOverride, Deleted: result.Deleted,
		DeletedLocal: result.DeletedLocal, UnlinkedShared: result.UnlinkedShared, ActiveChanged: result.ActiveChanged,
	}
	for _, provider := range result.Providers {
		out.Providers = append(out.Providers, configProviderToCore(provider))
	}
	return out, nil
}
