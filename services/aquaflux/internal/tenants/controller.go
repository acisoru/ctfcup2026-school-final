// Package tenants runs namespace reconciliation inside a shared controller process.
package tenants

import (
	"context"
	"errors"
	"log"
	"strings"
	"time"

	authn "k8s.io/api/authentication/v1"
	core "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/watch"
	"sigs.k8s.io/controller-runtime/pkg/client"

	water "aquaflux.ctfcup.kube/services/aquaflux/api/v1"
	"aquaflux.ctfcup.kube/services/aquaflux/internal/identity"
)

type Controller struct {
	API           client.Client
	Account       string
	NewReconciler func(namespace, token string) (func(context.Context), error)
}

type session struct {
	uid    types.UID
	cancel context.CancelFunc
	done   chan struct{}
}

func (c *Controller) Run(ctx context.Context) error {
	return c.run(ctx, time.Second, 5*time.Second)
}

func (c *Controller) run(ctx context.Context, poll, retry time.Duration) error {
	if c.API == nil || c.NewReconciler == nil ||
		(c.Account != identity.LabAccount && c.Account != identity.PolicyAccount) {
		return errors.New("expected a tenant lab or policy controller")
	}

	active := make(map[string]session)
	defer func() {
		for _, s := range active {
			s.cancel()
		}

		for _, s := range active {
			<-s.done
		}
	}()

	// Discovery follows registration events through a watch and falls back to
	// the polling scan whenever a watch cannot be established or it stops.
	for ctx.Err() == nil {
		snapshot, err := c.registrations(ctx)
		if err != nil {
			if ctx.Err() == nil {
				log.Printf("%s: could not list ready registrations; retrying", c.Account)
			}
		} else {
			c.reconcile(ctx, active, snapshot, retry)

			if wake := c.follow(ctx); wake != nil {
				select {
				case <-ctx.Done():
					wake.Stop()
					return nil
				case <-wake.ResultChan():
					// A registration changed; rescan immediately.
					wake.Stop()
					continue
				case <-time.After(poll):
					wake.Stop()
				}
			}
		}

		if !wait(ctx, poll) {
			break
		}
	}

	return nil
}

// follow starts a watch on registrations when the API supports it. The caller
// wakes on the first event or after the poll interval, whichever comes first;
// nil means the API client cannot watch.
func (c *Controller) follow(ctx context.Context) watch.Interface {
	watcher, ok := c.API.(client.WithWatch)
	if !ok {
		return nil
	}

	wake, err := watcher.Watch(
		ctx,
		&water.RegistrationList{},
		client.InNamespace("aquaflux-enrollment"),
	)
	if err != nil || wake == nil {
		return nil
	}

	return wake
}

func (c *Controller) registrations(ctx context.Context) (map[string]types.UID, error) {
	result := make(map[string]types.UID)
	cursor := ""

	for {
		var page water.RegistrationList
		if err := c.API.List(ctx, &page, client.InNamespace("aquaflux-enrollment"),
			client.Limit(500), client.Continue(cursor)); err != nil {
			return nil, err
		}

		for _, reg := range page.Items {
			id := identity.DeriveIdentity(reg.UID)
			if reg.Namespace != "aquaflux-enrollment" || reg.DeletionTimestamp != nil ||
				id.Namespace == "" || reg.Status.Namespace != id.Namespace ||
				!meta.IsStatusConditionTrue(reg.Status.Conditions, "Ready") {
				continue
			}

			result[id.Namespace] = reg.UID
		}

		if cursor = page.Continue; cursor == "" {
			return result, nil
		}
	}
}

func (c *Controller) reconcile(ctx context.Context, active map[string]session,
	snapshot map[string]types.UID, retry time.Duration) {
	for namespace, s := range active {
		if uid, exists := snapshot[namespace]; exists && uid == s.uid {
			continue
		}

		s.cancel()
		<-s.done
		delete(active, namespace)
	}

	for namespace, uid := range snapshot {
		if _, exists := active[namespace]; exists || ctx.Err() != nil {
			continue
		}

		tenantCtx, cancel := context.WithCancel(ctx)
		s := session{uid: uid, cancel: cancel, done: make(chan struct{})}
		active[namespace] = s

		go func() {
			defer close(s.done)

			c.runTenant(tenantCtx, namespace, retry)
		}()
	}
}

func (c *Controller) runTenant(ctx context.Context, namespace string, retry time.Duration) {
	for ctx.Err() == nil {
		token, err := c.token(ctx, namespace)
		if err == nil {
			var run func(context.Context)

			run, err = c.NewReconciler(namespace, token)
			if err == nil {
				run(ctx)
			}
		}

		if ctx.Err() == nil {
			log.Printf("%s: reconciliation for %s stopped; retrying", c.Account, namespace)
		}

		if !wait(ctx, retry) {
			return
		}
	}
}

func (c *Controller) token(ctx context.Context, namespace string) (string, error) {
	seconds := int64(86400)
	request := &authn.TokenRequest{
		Spec: authn.TokenRequestSpec{ExpirationSeconds: &seconds},
	}

	account := &core.ServiceAccount{ObjectMeta: metav1.ObjectMeta{
		Namespace: namespace, Name: c.Account,
	}}
	if err := c.API.SubResource("token").Create(ctx, account, request); err != nil {
		return "", err
	}

	if strings.TrimSpace(request.Status.Token) == "" ||
		!request.Status.ExpirationTimestamp.After(time.Now().Add(8*time.Hour)) {
		return "", errors.New("expected a worker token valid for the challenge runtime")
	}

	return request.Status.Token, nil
}

func wait(ctx context.Context, delay time.Duration) bool {
	timer := time.NewTimer(delay)
	defer timer.Stop()

	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}
