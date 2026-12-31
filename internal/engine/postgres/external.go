package postgres

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/url"
	"strconv"

	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/util/validation"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/splittingatom/isotope/api/v1alpha1"
	"github.com/splittingatom/isotope/internal/invalid"
	"github.com/splittingatom/isotope/internal/project"
)

// +kubebuilder:rbac:groups=traefik.io,resources=ingressroutetcps;middlewaretcps,verbs=create;patch;delete

// External is how databases are reached from outside the cluster: through Traefik, which tells
// them apart by the host name in the TLS handshake and passes the connection on as it is. The
// zero value offers no access from outside.
//
// Traefik has to see the address of the client. When it does not, it refuses everybody.
type External struct {
	// Domain that every name below leads to Traefik.
	Domain string
	// Port that clients connect to.
	Port int32
	// EntryPoint is Traefik's name for that port.
	EntryPoint string
	// Namespace that Traefik runs in.
	Namespace string
}

// Check says what is wrong with the settings.
func (e External) Check() error {
	if e.Domain == "" {
		return nil
	}
	if len(validation.IsDNS1123Subdomain(e.Domain)) > 0 {
		return fmt.Errorf("the domain for access from outside is %q; give a name such as db.example.com, without a star", e.Domain)
	}
	if e.Port < 1 || e.Port > 65535 || e.EntryPoint == "" {
		return errors.New("access from outside needs a port from 1 to 65535 and the name of one of Traefik's entry points")
	}
	return nil
}

// host is the name of a database outside the cluster. Two databases never share one, because
// neither part has a dot in it.
func (e External) host(db *v1alpha1.Database) string {
	return db.Name + "." + project.Of(db.Namespace) + "." + e.Domain
}

// WithExternal offers access from outside the cluster.
func WithExternal(e External) Option { return func(p *postgres) { p.external = e } }

// checkExposure refuses access from outside where it is not offered.
func (p postgres) checkExposure(before, after *v1alpha1.Database) error {
	if !after.Spec.Exposure.External || p.external.Domain != "" || before != nil && before.Spec.Exposure.External {
		return nil
	}
	return invalid.At("spec.exposure.external", "this installation does not offer access from outside the cluster; it does once external.domain is set in its Helm values")
}

func traefik(kind string, db *v1alpha1.Database, spec map[string]any) *unstructured.Unstructured {
	u := &unstructured.Unstructured{Object: map[string]any{}}
	if spec != nil {
		u.Object["spec"] = spec
	}
	u.SetGroupVersionKind(schema.GroupVersionKind{Group: "traefik.io", Version: "v1alpha1", Kind: kind})
	u.SetNamespace(db.Namespace)
	u.SetName(db.Name)
	return u
}

// expose opens a database to its allowed addresses, or closes it. It returns the address from
// outside, or nothing when there is none.
func (p postgres) expose(ctx context.Context, c client.Client, db *v1alpha1.Database) (string, error) {
	if !db.Spec.Exposure.External || p.external.Domain == "" {
		if p.external.Domain == "" && (db.Status.Endpoints == nil || db.Status.Endpoints.External == "") {
			return "", nil
		}
		// The way in goes first, and then what guards it.
		for _, kind := range []string{"IngressRouteTCP", "MiddlewareTCP"} {
			if err := c.Delete(ctx, traefik(kind, db, nil)); client.IgnoreNotFound(err) != nil && !meta.IsNoMatchError(err) {
				return "", err
			}
		}
		return "", nil
	}
	allowed := make([]any, len(db.Spec.Exposure.AllowedAddresses))
	for i, address := range db.Spec.Exposure.AllowedAddresses {
		allowed[i] = address
	}
	host := p.external.host(db)
	// Traefik serves no route whose middleware is missing, so nothing is open in between.
	for _, object := range []*unstructured.Unstructured{
		traefik("MiddlewareTCP", db, map[string]any{"ipAllowList": map[string]any{"sourceRange": allowed}}),
		traefik("IngressRouteTCP", db, map[string]any{
			"entryPoints": []any{p.external.EntryPoint},
			"routes": []any{map[string]any{
				"match":       "HostSNI(`" + host + "`)",
				"middlewares": []any{map[string]any{"name": db.Name}},
				"services":    []any{map[string]any{"name": poolerName(db), "port": int64(5432)}},
			}},
			// The database's own certificate and encryption, from end to end.
			"tls": map[string]any{"passthrough": true},
		}),
	} {
		if err := own(ctx, c, db, db.Name, object); err != nil {
			return "", err
		}
	}
	return net.JoinHostPort(host, strconv.Itoa(int(p.external.Port))), nil
}

// uri is a connection in one line. It holds a password.
func uri(host, port, database, role, password string) string {
	u := url.URL{Scheme: "postgresql", User: url.UserPassword(role, password), Host: net.JoinHostPort(host, port), Path: "/" + database, RawQuery: "sslmode=require"}
	return u.String()
}
