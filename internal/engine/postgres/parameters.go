package postgres

import (
	_ "embed"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"

	cnpg "github.com/cloudnative-pg/cloudnative-pg/pkg/postgres"
	"k8s.io/apimachinery/pkg/api/resource"

	"github.com/splittingatom/isotope/api/v1alpha1"
	"github.com/splittingatom/isotope/internal/invalid"
)

const (
	typeBoolean  = "boolean"
	typeEnum     = "enum"
	typeInteger  = "integer"
	typeReal     = "real"
	typeSize     = "size"
	typeDuration = "duration"
)

// setting is what Postgres itself says of a parameter.
type setting struct {
	majors []string
	v1alpha1.ParameterRule
}

//go:embed settings.tsv
var settingsTable string

// settings are the parameters of every version Isotope runs. Postgres does not start with one it
// does not know, or with a value it does not take, so neither may get as far as the server.
var settings = func() map[string]setting {
	all := map[string]setting{}
	for line := range strings.Lines(settingsTable) {
		f := strings.Split(strings.TrimSuffix(line, "\n"), "\t")
		if len(f) != 7 {
			continue // The heading.
		}
		s := setting{strings.Split(f[1], ","), v1alpha1.ParameterRule{Name: f[0], Type: f[2], RestartRequired: f[3] != "", Min: f[4], Max: f[5]}}
		if f[6] != "" {
			s.Values = strings.Split(f[6], "|")
		}
		all[f[0]] = s
	}
	return all
}()

// Why a parameter is locked.
const (
	fromPreset  = "it follows from the compute preset, so choose another preset instead"
	forPlatform = "replication, backups, TLS and failover depend on it"
	forSecrecy  = "with it on, passwords would be kept in the statistics"
)

// locked are the parameters nobody may change, whatever the policy says (R-CONF-4).
var locked = func() map[string]string {
	all := map[string]string{}
	for name := range cnpg.FixedConfigurationParameters {
		all[name] = forPlatform
	}
	for name := range strings.FieldsSeq(`
		wal_level max_wal_senders max_replication_slots wal_keep_size max_slot_wal_keep_size wal_log_hints sync_replication_slots
		wal_sender_timeout wal_receiver_timeout idle_replication_slot_timeout superuser_reserved_connections reserved_connections
		archive_library archive_timeout fsync full_page_writes wal_sync_method
		ssl_ciphers ssl_tls13_ciphers ssl_groups ssl_min_protocol_version ssl_max_protocol_version ssl_crl_dir ssl_sni hosts_file
		password_encryption scram_iterations krb_server_keyfile oauth_validator_libraries allow_alter_system
		session_preload_libraries local_preload_libraries dynamic_library_path extension_control_path output_plugin_libraries
		huge_pages huge_page_size shared_memory_type dynamic_shared_memory_type io_method
		zero_damaged_pages ignore_system_indexes ignore_checksum_failure ignore_invalid_pages allow_in_place_tablespaces`) {
		all[name] = forPlatform
	}
	for name := range strings.FieldsSeq(`shared_buffers effective_cache_size work_mem maintenance_work_mem max_connections`) {
		all[name] = fromPreset
	}
	all["pg_stat_statements.track_utility"] = forSecrecy
	return all
}()

// owners are the extensions whose parameters start with another name than theirs.
var owners = map[string]string{"hnsw": extensionVector, "ivfflat": extensionVector}

// ownerOf returns the extension a parameter belongs to, if a database can do without it.
func ownerOf(parameter string) string {
	prefix, _, dotted := strings.Cut(parameter, ".")
	if !dotted || prefix == "pg_stat_statements" || prefix == "auto_explain" {
		return ""
	}
	if owner, ok := owners[prefix]; ok {
		return owner
	}
	return prefix
}

var (
	units = map[string]map[string]float64{
		typeSize:     {"B": 1, "kB": 1 << 10, "MB": 1 << 20, "GB": 1 << 30, "TB": 1 << 40},
		typeDuration: {"us": 0.001, "ms": 1, "s": 1000, "min": 60_000, "h": 3_600_000, "d": 86_400_000},
	}
	number = regexp.MustCompile(`^(-?[0-9]+(?:\.[0-9]+)?) ?([A-Za-z]*)$`)
	whole  = regexp.MustCompile(`^-?[0-9]+$`)
)

// measure reads a number, an amount or a duration. Postgres takes the last two without a unit
// too, each parameter in a unit of its own. That is a trap, so here only 0 and -1 go without.
func measure(kind, text string) (float64, bool) {
	m := number.FindStringSubmatch(text)
	if m == nil || kind != typeReal && kind != typeDuration && !whole.MatchString(m[1]) {
		return 0, false
	}
	n, err := strconv.ParseFloat(m[1], 64)
	if err != nil {
		return 0, false
	}
	if m[2] == "" {
		return n, units[kind] == nil || n == 0 || n == -1
	}
	unit, ok := units[kind][m[2]]
	return n * unit, ok && n >= 0
}

// takes says in words what a rule accepts.
func takes(r v1alpha1.ParameterRule) string {
	what := map[string]string{typeInteger: "a whole number", typeReal: "a number", typeSize: `an amount with its unit, such as "64MB",`, typeDuration: `a duration with its unit, such as "30s",`}[r.Type]
	switch {
	case r.Type == typeBoolean:
		return "on or off"
	case r.Type == typeEnum:
		return "one of: " + strings.Join(r.Values, "; ")
	case r.Min != "" && r.Max != "":
		return fmt.Sprintf("%s from %s to %s", what, r.Min, r.Max)
	case r.Min != "":
		return fmt.Sprintf("%s of at least %s", what, r.Min)
	case r.Max != "":
		return fmt.Sprintf("%s of at most %s", what, r.Max)
	}
	return strings.TrimSuffix(what, ",")
}

func accepts(r v1alpha1.ParameterRule, value string) bool {
	switch r.Type {
	case typeBoolean:
		return slices.Contains([]string{"on", "off", "true", "false"}, value)
	case typeEnum:
		return slices.Contains(r.Values, value)
	}
	n, ok := measure(r.Type, value)
	if !ok {
		return false
	}
	if least, bounded := measure(r.Type, r.Min); bounded && n < least {
		return false
	}
	most, bounded := measure(r.Type, r.Max)
	return !bounded || n <= most
}

// effective fills what a rule leaves open with Postgres' own limits.
func effective(r v1alpha1.ParameterRule) v1alpha1.ParameterRule {
	known := settings[r.Name]
	if r.Min == "" {
		r.Min = known.Min
	}
	if r.Max == "" {
		r.Max = known.Max
	}
	r.RestartRequired = r.RestartRequired || known.RestartRequired
	return r
}

// CheckPolicy refuses a rule that would let a database be given something its server cannot
// start with, or that would open a locked parameter.
func (postgres) CheckPolicy(policy *v1alpha1.ParameterPolicy) error {
	for i, r := range policy.Spec.Parameters {
		at := func(field, format string, args ...any) error {
			return invalid.At(fmt.Sprintf("spec.parameters[%d].%s", i, field), format, args...)
		}
		if why := locked[r.Name]; why != "" {
			return at("name", "the parameter %q is locked: %s", r.Name, why)
		}
		known, ok := settings[r.Name]
		if !ok {
			return at("name", "Postgres has no parameter %q; look at how it is spelled, in lowercase letters", r.Name)
		}
		if known.Type == "string" {
			// Nothing says which texts it takes, so the administrator has to.
			if r.Type != typeEnum {
				return at("type", "the parameter %q takes text, and Postgres does not start with a wrong one; give the type enum and the values to choose from", r.Name)
			}
		} else if r.Type != known.Type {
			return at("type", "the parameter %q is of the type %s, not %s", r.Name, known.Type, r.Type)
		}
		if r.RestartRequired != known.RestartRequired {
			return at("restartRequired", "restartRequired has to be %t for the parameter %q, because that is how Postgres takes a change of it", known.RestartRequired, r.Name)
		}
		for _, value := range r.Values {
			if strings.ContainsFunc(value, func(c rune) bool { return c < ' ' }) || known.Type == typeEnum && !slices.Contains(known.Values, value) {
				return at("values", "the parameter %q does not take %q; Postgres takes %s", r.Name, value, takes(known.ParameterRule))
			}
		}
		for field, limit := range map[string]string{"min": r.Min, "max": r.Max} {
			if limit != "" && !accepts(known.ParameterRule, limit) {
				return at(field, "%s of the parameter %q is %q; Postgres takes %s", field, r.Name, limit, takes(known.ParameterRule))
			}
		}
		least, low := measure(r.Type, r.Min)
		if most, high := measure(r.Type, r.Max); low && high && least > most {
			return at("min", "min of the parameter %q is %s, which is more than max, %s", r.Name, r.Min, r.Max)
		}
	}
	return nil
}

// checkParameters refuses what the policy does not allow. What a database had already is left
// alone, unless it cannot work with the rest.
func checkParameters(policy *v1alpha1.ParameterPolicy, before, after *v1alpha1.Database) error {
	const field = "spec.postgres.parameters"
	wanted := after.Spec.Postgres.Parameters
	var had map[string]string
	if before != nil {
		had = before.Spec.Postgres.Parameters
	}
	major := after.Spec.Postgres.Version
	exists := func(name string) bool {
		known, ok := settings[name]
		return !ok || slices.Contains(known.majors, major)
	}
	for _, name := range slices.Sorted(maps.Keys(wanted)) {
		if owner := ownerOf(name); owner != "" && !slices.Contains(extensions(after), owner) {
			return invalid.At(field, "the parameter %q belongs to the extension %q, which is not enabled; enable that, or leave the parameter out", name, owner)
		}
		if value, ok := had[name]; ok && value == wanted[name] {
			continue
		}
		if why := locked[name]; why != "" {
			return invalid.At(field, "the parameter %q is locked: %s", name, why)
		}
		at := slices.IndexFunc(policy.Spec.Parameters, func(r v1alpha1.ParameterRule) bool { return r.Name == name })
		if at < 0 {
			var names []string
			for _, r := range policy.Spec.Parameters {
				if exists(r.Name) {
					names = append(names, r.Name)
				}
			}
			slices.Sort(names)
			if len(names) == 0 {
				return invalid.At(field, "the parameter %q cannot be set; the platform administrator allows none", name)
			}
			return invalid.At(field, "the parameter %q cannot be set; those that can are: %s", name, strings.Join(names, ", "))
		}
		if !exists(name) {
			return invalid.At(field, "Postgres %s has no parameter %q", major, name)
		}
		if rule := effective(policy.Spec.Parameters[at]); !accepts(rule, wanted[name]) {
			return invalid.At(field, "the parameter %q cannot be %q; it takes %s", name, wanted[name], takes(rule))
		}
	}
	return checkWAL(wanted, after.Spec.Storage)
}

// checkWAL keeps the log of changes smaller than the volume it is on, with the data.
func checkWAL(wanted map[string]string, storage resource.Quantity) error {
	const field = "spec.postgres.parameters"
	read := func(name, usual string) (string, float64) {
		text := usual
		if value, ok := wanted[name]; ok {
			text = value
		}
		n, _ := measure(typeSize, text)
		return text, n
	}
	least, low := read("min_wal_size", "80MB")
	most, high := read("max_wal_size", "1GB")
	if low >= high {
		return invalid.At(field, "min_wal_size is %s, which has to be less than max_wal_size, %s", least, most)
	}
	if _, set := wanted["max_wal_size"]; set && high >= storage.AsApproximateFloat64() {
		return invalid.At(field, "max_wal_size is %s, which has to be less than the storage of %s, because the data is there too", most, storage.String())
	}
	return nil
}

// restartingParameters are those whose change waits for a start of the server.
func restartingParameters(before, after *v1alpha1.Database, policy *v1alpha1.ParameterPolicy) (names []string) {
	had, has := before.Spec.Postgres.Parameters, after.Spec.Postgres.Parameters
	for _, name := range slices.Compact(slices.Sorted(slices.Values(slices.Concat(slices.Collect(maps.Keys(had)), slices.Collect(maps.Keys(has)))))) {
		was, before := had[name]
		is, after := has[name]
		if was == is && before == after {
			continue
		}
		restart := settings[name].RestartRequired
		for _, r := range policy.Spec.Parameters {
			restart = restart || r.Name == name && r.RestartRequired
		}
		if restart {
			names = append(names, name)
		}
	}
	return names
}
