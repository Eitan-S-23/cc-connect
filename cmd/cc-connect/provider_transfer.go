package main

import (
	"github.com/chenhg5/cc-connect/config"
	"github.com/chenhg5/cc-connect/core"
)

func wireProviderTransfer(engine *core.Engine, projectName string) {
	engine.SetProviderTransferFuncs(func() ([]byte, int, error) {
		return config.ExportProjectProviders(projectName)
	}, func(bundles [][]byte) (*core.ProviderImportResult, error) {
		result, err := config.ImportProjectProviders(projectName, bundles)
		return providerImportResultToCore(result, err)
	})
	engine.SetProviderReplaceFunc(func(bundles [][]byte) (*core.ProviderImportResult, error) {
		result, err := config.ReplaceProjectProviders(projectName, bundles)
		return providerImportResultToCore(result, err)
	})
}

func providerImportResultToCore(result *config.ProviderImportResult, err error) (*core.ProviderImportResult, error) {
	if err != nil {
		return nil, err
	}
	providers := make([]core.ProviderConfig, len(result.Providers))
	for i, p := range result.Providers {
		providers[i] = configProviderToCore(p)
	}
	return &core.ProviderImportResult{
		Added: result.Added, SkippedName: result.SkippedName,
		SkippedCredentials: result.SkippedCredentials, Providers: providers,
		ActiveProvider: result.ActiveProvider,
	}, nil
}
