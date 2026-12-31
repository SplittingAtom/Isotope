package prometheus

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestAsk(t *testing.T) {
	var asked, answer string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked = r.URL.Path + "?" + func() string { b, _ := io.ReadAll(r.Body); return string(b) }()
		_, _ = io.WriteString(w, answer)
	}))
	defer server.Close()
	c, err := New(server.URL + "/")
	if err != nil {
		t.Fatal(err)
	}
	from := time.Unix(1000, 0)

	answer = `{"status":"success","data":{"resultType":"matrix","result":[{"metric":{"pod":"a-1"},"values":[[1000,"1.5"],[1060.5,"NaN"],[1120,"+Inf"],[1180,"2"]]},{"metric":{"pod":"a-2"},"values":[[1000,"NaN"]]}]}}`
	lines, err := c.Range(t.Context(), `up{pod="a"}`, from, from.Add(time.Hour), time.Minute)
	if err != nil || len(lines) != 1 || lines[0].Labels["pod"] != "a-1" || len(lines[0].Points) != 2 || lines[0].Points[1] != (Point{time.Unix(1180, 0).UTC(), 2}) {
		t.Errorf("%+v, %v", lines, err)
	}
	if asked != "/api/v1/query_range?end=4600.000&query=up%7Bpod%3D%22a%22%7D&start=1000.000&step=60" {
		t.Error(asked)
	}
	answer = `{"status":"success","data":{"resultType":"vector","result":[{"metric":{},"value":[1000,"7"]}]}}`
	if lines, err := c.Now(t.Context(), "up"); err != nil || len(lines) != 1 || lines[0].Points[0].Value != 7 {
		t.Errorf("%+v, %v", lines, err)
	}
	answer = `{"status":"error","error":"parse error"}`
	if _, err := c.Now(t.Context(), "up"); err == nil || !strings.Contains(err.Error(), "parse error") {
		t.Error(err)
	}
	answer = "<html>"
	if _, err := c.Now(t.Context(), "up"); err == nil || !strings.Contains(err.Error(), "not as it does") {
		t.Error(err)
	}
	for _, bad := range []string{"", "prometheus:9090", "ftp://prometheus", "http://"} {
		if _, err := New(bad); err == nil {
			t.Errorf("%q was accepted", bad)
		}
	}
}
