package postgres_test

import (
	"context"
	"errors"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/policyregistry"
	"weave-os/router/internal/postgres"
	"weave-os/router/internal/postgres/serving"
)

func TestServingAdmissionReleasesPoolDuringAuthoritativeRead(t *testing.T) {
	fixture := newAdmissionPoolFixture(t)
	readFailed := errors.New("synthetic release state unavailable")
	_, _, err := fixture.admissions.Admit(t.Context(), fixture.installationID, fixture.key.ID, "conversation", func(ctx context.Context, _ policyregistry.SerializedAdmission) (policyregistry.SessionReleaseBinding, error) {
		// Registry I/O can block while the only pool connection must remain usable.
		readCtx, cancel := context.WithTimeout(ctx, 250*time.Millisecond)
		defer cancel()
		var answer int
		require.NoError(t, fixture.pool.QueryRow(readCtx, "SELECT 1").Scan(&answer))
		return policyregistry.SessionReleaseBinding{}, readFailed
	})
	require.ErrorIs(t, err, readFailed)
	requireNoAdmissionBinding(t, fixture)
}

func TestServingAdmissionRechecksRevocationAfterAuthoritativeRead(t *testing.T) {
	fixture := newAdmissionPoolFixture(t)
	_, _, err := fixture.admissions.Admit(t.Context(), fixture.installationID, fixture.key.ID, "conversation", func(ctx context.Context, _ policyregistry.SerializedAdmission) (policyregistry.SessionReleaseBinding, error) {
		writeCtx, cancel := context.WithTimeout(ctx, 250*time.Millisecond)
		defer cancel()
		count, err := fixture.keys.SoftDelete(writeCtx, fixture.installationID, fixture.key.ID)
		require.NoError(t, err)
		require.EqualValues(t, 1, count)
		return policyregistry.SessionReleaseBinding{}, nil
	})
	require.ErrorIs(t, err, auth.ErrInvalidToken)
	requireNoAdmissionBinding(t, fixture)
}

func TestServingAdmissionRetriesAfterAnotherRequestBinds(t *testing.T) {
	fixture := newAdmissionPoolFixture(t)
	var winner policyregistry.SessionReleaseBinding
	var reads int
	_, admitted, err := fixture.admissions.Admit(t.Context(), fixture.installationID, fixture.key.ID, "conversation", func(ctx context.Context, input policyregistry.SerializedAdmission) (policyregistry.SessionReleaseBinding, error) {
		reads++
		if input.Previous != nil {
			require.Equal(t, winner.ActivationID, input.Previous.ActivationID)
			return *input.Previous, nil
		}
		var err error
		_, winner, err = fixture.admissions.Admit(ctx, fixture.installationID, fixture.key.ID, "conversation", syntheticFirstBinding)
		require.NoError(t, err)
		return syntheticFirstBinding(ctx, input)
	})
	require.NoError(t, err)
	require.Equal(t, 2, reads)
	require.Equal(t, winner.ActivationID, admitted.ActivationID)
	require.True(t, winner.CreatedAt.Equal(admitted.CreatedAt))
}

func TestRetainedServingAdmissionDoesNotRereadAfterTimestampRefresh(t *testing.T) {
	fixture := newAdmissionPoolFixture(t)
	admit := func(choose policyregistry.AdmissionDecision) (policyregistry.SessionReleaseBinding, error) {
		_, binding, err := fixture.admissions.Admit(t.Context(), fixture.installationID, fixture.key.ID, "conversation", choose)
		return binding, err
	}
	_, err := admit(syntheticFirstBinding)
	require.NoError(t, err)
	var reads int
	var refreshed time.Time
	result, err := admit(func(ctx context.Context, input policyregistry.SerializedAdmission) (policyregistry.SessionReleaseBinding, error) {
		reads++
		binding := *input.Previous
		binding.LastAdmittedAt, err = input.Clock(ctx)
		if err != nil || reads != 1 {
			return binding, err
		}
		peer, peerErr := admit(func(ctx context.Context, input policyregistry.SerializedAdmission) (policyregistry.SessionReleaseBinding, error) {
			peer := *input.Previous
			peer.LastAdmittedAt, err = input.Clock(ctx)
			return peer, err
		})
		refreshed = peer.LastAdmittedAt
		return binding, peerErr
	})
	require.NoError(t, err)
	require.Equal(t, 1, reads)
	require.True(t, result.LastAdmittedAt.Equal(refreshed))
}

func syntheticFirstBinding(ctx context.Context, input policyregistry.SerializedAdmission) (policyregistry.SessionReleaseBinding, error) {
	now, err := input.Clock(ctx)
	digest := strings.Repeat("a", 64)
	ref := policyregistry.ObjectRef{URI: "gs://fixture/objects/" + digest, SHA256: digest, Generation: 1}
	return policyregistry.SessionReleaseBinding{
		Selection: policyregistry.ServingSelection{Release: ref, Binding: ref},
		Target:    input.Projection.Target, ActivationID: uuid.NewString(), BindingGeneration: 1,
		CreatedAt: now, LastAdmittedAt: now,
	}, err
}

func requireNoAdmissionBinding(t *testing.T, fixture admissionPoolFixture) {
	t.Helper()
	var count int
	require.NoError(t, fixture.pool.QueryRow(t.Context(), `SELECT count(*) FROM router.session_release_bindings WHERE installation_id = $1`, fixture.installationID).Scan(&count))
	require.Zero(t, count)
}

type admissionPoolFixture struct {
	pool           *pgxpool.Pool
	admissions     *serving.ServingAdmissionRepo
	installationID string
	keys           auth.APIKeyRepository
	key            *auth.APIKey
}

func newAdmissionPoolFixture(t *testing.T) admissionPoolFixture {
	t.Helper()
	dsn := os.Getenv("ROUTER_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("ROUTER_TEST_DATABASE_URL not set")
	}
	u, err := url.Parse(dsn)
	require.NoError(t, err)
	require.Contains(t, []string{"localhost", "127.0.0.1", "::1"}, u.Hostname())
	config, err := pgxpool.ParseConfig(dsn)
	require.NoError(t, err)
	config.MinConns, config.MaxConns = 0, 1
	pool, err := pgxpool.NewWithConfig(t.Context(), config)
	require.NoError(t, err)
	t.Cleanup(pool.Close)
	repos := postgres.NewRepository(pool, auth.NoOpEncryptor{})
	installation, err := repos.Installations.Create(t.Context(), auth.CreateInstallationParams{ExternalID: uuid.NewString()[:24], Name: "admission pool fixture"})
	require.NoError(t, err)
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM router.model_router_installations WHERE id = $1`, installation.ID)
	})
	svc := auth.NewService(repos.Installations, repos.APIKeys, repos.ExternalAPIKeys, repos.Users, auth.NoOpAPIKeyCache{}, nil, time.Now)
	key, _, err := svc.IssueScopedAPIKey(t.Context(), installation.ID, auth.ScopeRouting, nil, nil)
	require.NoError(t, err)
	admissions, err := serving.NewServingAdmissionRepo(pool, policyregistry.EnvironmentProd)
	require.NoError(t, err)
	admissions, err = admissions.ForWorker(policyregistry.TargetStable, policyregistry.ChannelStable)
	require.NoError(t, err)
	return admissionPoolFixture{pool: pool, admissions: admissions, installationID: installation.ID, keys: repos.APIKeys, key: key}
}
