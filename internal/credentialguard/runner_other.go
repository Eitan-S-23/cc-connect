//go:build !linux

package credentialguard

import (
	"context"
	"net/http"
)

func (*Process) listen() error { return ErrPlatform }

type noDelivery struct{}

func (noDelivery) RoundTrip(*http.Request) (*http.Response, error) { return nil, ErrPlatform }
func DeliveryClient() *http.Client                                 { return &http.Client{Transport: noDelivery{}} }

func namespacesAvailable(context.Context) bool { return false }

func trustedRunner(string) bool { return false }
