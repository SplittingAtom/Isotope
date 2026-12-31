package postgres

import (
	"context"
	"errors"
	"strings"

	cnpgv1 "github.com/cloudnative-pg/cloudnative-pg/api/v1"
	"github.com/jackc/pgx/v5"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/splittingatom/isotope/api/v1alpha1"
	"github.com/splittingatom/isotope/internal/engine"
)

// Isotope is no superuser, and cannot make or end one. It makes a role as for any credential, the
// operator raises that to a superuser, and lowers it again before Isotope removes it.

var errRaising, errLowering = errors.New("CloudNativePG is giving the role the rights of a superuser"), errors.New("CloudNativePG is taking the rights of a superuser from the role")

// raised is the operator's resource for such a role.
func raised(db *v1alpha1.Database, role string) *cnpgv1.DatabaseRole {
	// With a dot, so that it is not the resource of anything else.
	return &cnpgv1.DatabaseRole{ObjectMeta: metav1.ObjectMeta{Name: db.Name + "." + strings.TrimPrefix(role, rolePrefix), Namespace: db.Namespace}, Spec: cnpgv1.DatabaseRoleSpec{
		ClusterRef: corev1.LocalObjectReference{Name: db.Name},
		// It is lowered and not dropped by the operator, which would not know whose its tables are then.
		ReclaimPolicy:     cnpgv1.DatabaseRoleReclaimRetain,
		RoleConfiguration: cnpgv1.RoleConfiguration{Name: role, ConnectionLimit: -1, InRoles: []string{inside(db)}},
	}}
}

// raise makes a superuser, as far as is possible now.
func (p postgres) raise(ctx context.Context, c client.Client, db *v1alpha1.Database, login engine.Login) error {
	if login.ValidUntil == nil {
		return errors.New("a superuser needs a time limit")
	}
	wanted, there := raised(db, login.Role), &cnpgv1.DatabaseRole{}
	switch err := c.Get(ctx, client.ObjectKeyFromObject(wanted), there); {
	case err == nil:
		if there.Status.Applied == nil || there.Status.ObservedGeneration != there.Generation {
			return errRaising
		}
		if !*there.Status.Applied {
			return errors.New("CloudNativePG could not make the role a superuser: " + there.Status.Message)
		}
		return nil
	case !apierrors.IsNotFound(err):
		return err
	}
	conn, err := p.open(ctx, c, db, "")
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close(context.WithoutCancel(ctx)) }()
	if err := grant(ctx, conn, inside(db), login, true); err != nil {
		return err
	}
	// Without a password here, the operator leaves the one that the role has.
	wanted.Spec.Superuser, wanted.Spec.Login, wanted.Spec.ValidUntil = true, true, &metav1.Time{Time: login.ValidUntil.UTC()}
	if err := own(ctx, c, db, db.Name, wanted); err != nil {
		return err
	}
	return errRaising
}

// lower has the operator take the rights of superusers from roles, and then let go of them. It
// fails with errLowering until all of them are ordinary roles that the operator does not know.
func (p postgres) lower(ctx context.Context, c client.Client, conn *pgx.Conn, db *v1alpha1.Database, roles ...string) error {
	waits := false
	for _, role := range roles {
		var super bool
		if err := conn.QueryRow(ctx, "SELECT coalesce((SELECT rolsuper FROM pg_roles WHERE rolname = $1), false)", role).Scan(&super); err != nil {
			return err
		}
		wanted := raised(db, role)
		if !super {
			// The operator may still be at work on its resource, and makes a role that it does not
			// find. So the role stays until the operator has let go of the resource.
			switch err := c.Delete(ctx, wanted); {
			case err == nil:
				waits = true
			case !apierrors.IsNotFound(err):
				return err
			}
			continue
		}
		waits = true
		wanted.Spec.DisablePassword = true
		if err := own(ctx, c, db, db.Name, wanted); err != nil {
			return err
		}
	}
	if waits {
		return errLowering
	}
	return nil
}
