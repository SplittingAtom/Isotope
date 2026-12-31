package api_test

import (
	"strconv"
	"strings"
	"testing"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

func TestAccessFromOutside(t *testing.T) {
	w := newWorld(t)
	w.operate(t)
	w.must(t, "key-admin", "POST", "/object-stores", goodStore, 201)
	eventually(t, "the store", func() string {
		if a := w.must(t, "key-admin", "GET", "/object-stores", "", 200); !strings.Contains(a.text, `"phase":"Ready"`) {
			return a.text
		}
		return ""
	})
	w.must(t, "key-admin", "POST", "/projects", `{"name":"shop","objectStore":"main","groups":{"owners":["Shop Leads"],"members":["Shop"],"viewers":["Support"]}}`, 201)
	eventually(t, "the project", func() string {
		if a := w.must(t, "key-admin", "GET", "/projects/shop", "", 200); a.at("status.phase") != "Ready" {
			return a.text
		}
		return ""
	})
	const orders = "/projects/shop/databases/orders"
	settled := func(address string) {
		t.Helper()
		eventually(t, "the address from outside to be "+strconv.Quote(address), func() string {
			a := w.call(t, "key-member", "GET", orders, "")
			if got, _ := a.at("endpoints.external").(string); got != address || a.at("status.phase") != "Ready" || a.at("operation.phase") != "Succeeded" {
				return a.text
			}
			return ""
		})
	}
	route := func() error {
		u := &unstructured.Unstructured{}
		u.SetGroupVersionKind(schema.GroupVersionKind{Group: "traefik.io", Version: "v1alpha1", Kind: "IngressRouteTCP"})
		return w.kube.Get(t.Context(), client.ObjectKey{Namespace: "iso-shop", Name: "orders"}, u)
	}

	if a := w.must(t, "key-member", "GET", "/connection-options", "", 200); a.at("externalAccess") != true || a.at("address") != "127.0.0.1/32" || a.at("credentialHours") != 8.0 || a.at("maxCredentialHours") != 168.0 {
		t.Error(a.text)
	}
	w.must(t, "key-member", "POST", "/projects/shop/databases", `{"name":"orders","preset":"small","storage":"1Gi","postgres":{"version":"18"}}`, 201)
	settled("")
	if err := route(); !apierrors.IsNotFound(err) {
		t.Errorf("a new database has a way in: %v", err)
	}
	if a := w.must(t, "key-member", "PATCH", orders, `{"exposure":{"external":true}}`, 422); !strings.Contains(a.text, "at least one entry in allowedAddresses") {
		t.Error(a.text)
	}
	if a := w.must(t, "key-member", "PATCH", orders, `{"exposure":{"external":true,"allowedAddresses":["203.0.113.7"]}}`, 422); !strings.Contains(a.text, "a range such as 203.0.113.7/32") {
		t.Error(a.text)
	}
	const on = `{"exposure":{"external":true,"allowedAddresses":["203.0.113.7/32"]}}`
	w.must(t, "key-viewer", "PATCH", orders, on, 403)
	w.must(t, "key-member", "PATCH", orders, on, 200)
	settled("orders.shop.db.example.com:443")
	if err := route(); err != nil {
		t.Error(err)
	}
	a := w.must(t, "key-member", "POST", orders+"/personal-credentials", `{"access":"read-only"}`, 201)
	if uri, _ := a.at("uri").(string); a.at("external") != true || a.at("host") != "orders.shop.db.example.com" || !strings.Contains(uri, "@orders.shop.db.example.com:443/") {
		t.Errorf("a person is sent to %v", a.at("host"))
	}
	w.isoctl(t)
	w.must(t, "key-member", "PATCH", orders, `{"exposure":{"external":false}}`, 200)
	settled("")
	if err := route(); !apierrors.IsNotFound(err) {
		t.Errorf("the way in is still there: %v", err)
	}
	history := w.must(t, "key-viewer", "GET", "/projects/shop/audit?limit=20", "", 200).text
	for _, detail := range []string{"exposure.external: false → true; exposure.allowedAddresses: none → 203.0.113.7/32", "exposure.external: true → false; exposure.allowedAddresses: 203.0.113.7/32 → none"} {
		if !strings.Contains(history, detail) {
			t.Errorf("the history lacks %q: %s", detail, history)
		}
	}
}
