package controller

import (
	"context"
	"log/slog"
	"reflect"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/splittingatom/isotope/api/v1alpha1"
	"github.com/splittingatom/isotope/internal/engine"
	"github.com/splittingatom/isotope/internal/identity"
)

// +kubebuilder:rbac:groups=isotope.splittingatom.io,resources=postgrescatalogs;computepresets;parameterpolicies,verbs=get;list;watch;create

// firstInstall gives a new installation what it needs to be used at once: a project that the
// groups Catalyst seeds can use (R-GOV-2), and what each engine starts with. Each kind is
// created only while there is none of it. The controller does it and not the chart, so that an
// upgrade never puts back what people changed.
type firstInstall struct {
	client  client.Client
	live    client.Reader
	project string
	engines engine.Set
	log     *slog.Logger
}

// NeedLeaderElection has only the acting replica do it.
func (*firstInstall) NeedLeaderElection() bool { return true }

// Start tries until everything is there.
func (f *firstInstall) Start(ctx context.Context) error {
	lists := []client.ObjectList{&v1alpha1.PlatformSettingsList{Items: []v1alpha1.PlatformSettings{{ObjectMeta: metav1.ObjectMeta{Name: v1alpha1.SettingsName}}}}}
	for _, e := range f.engines.All() {
		lists = append(lists, e.Defaults()...)
	}
	if f.project != "" {
		lists = append(lists, &v1alpha1.ProjectList{Items: []v1alpha1.Project{{ObjectMeta: metav1.ObjectMeta{Name: f.project},
			Spec: v1alpha1.ProjectSpec{Groups: v1alpha1.GroupBindings{
				Owners:  []string{identity.SeededOwnersGroup},
				Members: []string{identity.SeededMembersGroup},
				Viewers: []string{identity.SeededViewersGroup},
			}}}}})
	}
	for _, list := range lists {
		// Decided once for each kind: after the first is created there are some, and the rest
		// still have to come.
		var missing []client.Object
		f.retry(ctx, func() (err error) { missing, err = f.missing(ctx, list); return err })
		for _, object := range missing {
			f.retry(ctx, func() error {
				err := f.client.Create(ctx, object)
				if apierrors.IsAlreadyExists(err) {
					return nil
				}
				return err
			})
		}
	}
	return nil
}

func (f *firstInstall) retry(ctx context.Context, try func() error) {
	for ctx.Err() == nil {
		err := try()
		if err == nil {
			return
		}
		f.log.WarnContext(ctx, "a new installation could not be filled in yet", "error", err)
		select {
		case <-ctx.Done():
		case <-time.After(recheck):
		}
	}
}

// missing returns the objects of the list when there are none of their kind.
func (f *firstInstall) missing(ctx context.Context, list client.ObjectList) ([]client.Object, error) {
	existing := reflect.New(reflect.TypeOf(list).Elem()).Interface().(client.ObjectList)
	if err := f.live.List(ctx, existing, client.Limit(1)); err != nil {
		return nil, err
	}
	if meta.LenList(existing) > 0 {
		return nil, nil
	}
	items, err := meta.ExtractList(list)
	if err != nil {
		return nil, err
	}
	objects := make([]client.Object, len(items))
	for i, item := range items {
		objects[i] = item.(client.Object)
	}
	return objects, nil
}
