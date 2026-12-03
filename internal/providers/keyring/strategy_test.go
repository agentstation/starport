package keyring

import (
	"errors"
	"testing"

	"github.com/agentstation/starport/internal/failure"
	"github.com/stretchr/testify/require"
)

func TestStrategyOrdersAllThreeSources(t *testing.T) {
	tests := []struct {
		strategy Strategy
		want     []CredentialSource
	}{
		{
			strategy: OperatorFirst,
			want: []CredentialSource{
				SourceEnvironment, SourceShared, SourceBYOK,
			},
		},
		{
			strategy: BYOKFirst,
			want: []CredentialSource{
				SourceBYOK, SourceEnvironment, SourceShared,
			},
		},
		{strategy: BYOKOnly, want: []CredentialSource{SourceBYOK}},
	}
	for _, test := range tests {
		t.Run(string(test.strategy), func(t *testing.T) {
			require.Equal(t, test.want, test.strategy.Sources())
		})
	}

	withoutOperator := UnavailableFailure("acme", ErrKeyNotFound)
	withOperator := UnavailableFailure("acme", errors.New("operator material exists"))
	require.Equal(t, withoutOperator.Kind(), withOperator.Kind())
	require.Equal(t, withoutOperator.SafeMessage(), withOperator.SafeMessage())
	// byok_only is the whole of the deny story: it withholds both operator
	// planes, because an environment credential and a shared credential are
	// the same operator's money.
	require.NotContains(t, BYOKOnly.Sources(), SourceEnvironment)
	require.NotContains(t, BYOKOnly.Sources(), SourceShared)
	require.False(t, BYOKOnly.AllowsOperatorCredentials())
	require.True(t, OperatorFirst.AllowsOperatorCredentials())
	require.True(t, BYOKFirst.AllowsOperatorCredentials())

	for _, terminal := range []string{"permission", "validation", "timeout", "canceled", "internal"} {
		t.Run(terminal, func(t *testing.T) {
			providerFailure := failureForStrategyTest(terminal)
			require.False(t, CanAdvance(providerFailure))
		})
	}
	for _, eligible := range []failure.Kind{
		failure.Authentication, failure.Permission, failure.Billing,
	} {
		require.True(t, CanAdvance(failure.New(
			eligible,
			"eligible",
			false,
			failure.ProviderDetails{StateScope: failure.ScopeCredential},
			nil,
		)))
	}
	// The classifier gives quota and rate-limit failures offering scope, so a
	// credential scope on them is not a shape the provider error path makes.
	// Even so, they do not advance the source.
	for _, offeringKind := range []failure.Kind{failure.Quota, failure.RateLimit} {
		require.False(t, CanAdvance(failure.New(
			offeringKind,
			"offering",
			false,
			failure.ProviderDetails{StateScope: failure.ScopeCredential},
			nil,
		)))
	}
}

func failureForStrategyTest(kind string) *failure.Failure {
	return failure.New(failure.Kind(kind), "terminal", false, failure.ProviderDetails{}, nil)
}
