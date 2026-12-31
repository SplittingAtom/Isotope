package project

import (
	"context"
	"fmt"
	"strings"

	"k8s.io/apimachinery/pkg/api/resource"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/splittingatom/isotope/api/v1alpha1"
	"github.com/splittingatom/isotope/internal/history"
)

// BackupCPU and BackupMemory are what the backup helper in each database pod asks Kubernetes
// for. It is not charged to the project (R-GOV-4 counts instances at their preset).
const (
	BackupCPU    = "10m"
	BackupMemory = "64Mi"
)

// maxInstances of one database: a primary, a standby and five read replicas.
const maxInstances = 7

// Compute is what Kubernetes has to allow the pods of a project for its quota to fit. The
// helpers come on top, for as many instances as there could be. The exact limit is the
// admission check's; this one stands behind it.
func Compute(quota v1alpha1.Quota) (cpu, memory resource.Quantity) {
	pods := int64(*quota.Databases) * maxInstances
	cpu, memory = resource.MustParse(BackupCPU), resource.MustParse(BackupMemory)
	cpu.Mul(pods)
	memory.Mul(pods)
	cpu.Add(*quota.CPU)
	memory.Add(*quota.Memory)
	return cpu, memory
}

// Amounts is a use of the four things a quota limits.
type Amounts struct {
	CPU, Memory, Storage resource.Quantity
	Databases            int64
}

// Add adds another use to this one.
func (a *Amounts) Add(b Amounts) {
	a.CPU.Add(b.CPU)
	a.Memory.Add(b.Memory)
	a.Storage.Add(b.Storage)
	a.Databases += b.Databases
}

// Quota returns the amounts in the form a project's status has.
func (a Amounts) Quota() v1alpha1.Quota {
	databases := int32(min(a.Databases, 1<<31-1)) //nolint:gosec // Bounded here.
	return v1alpha1.Quota{CPU: &a.CPU, Memory: &a.Memory, Storage: &a.Storage, Databases: &databases}
}

// Instances is how many copies of its data a database has.
func Instances(db *v1alpha1.Database) int64 {
	n := 1 + int64(db.Spec.ReadReplicas)
	if db.Spec.Shape == v1alpha1.ShapeHighlyAvailable {
		n++
	}
	return n
}

// Use is what a database takes from its project's quota (R-GOV-4). Every instance counts.
// Poolers do not, and a stopped database counts for its storage only.
func Use(db *v1alpha1.Database, preset *v1alpha1.ComputePreset) Amounts {
	n := Instances(db)
	use := Amounts{Databases: 1, Storage: db.Spec.Storage.DeepCopy()}
	use.Storage.Mul(n)
	if db.Spec.State != v1alpha1.StateStopped {
		use.CPU, use.Memory = preset.Spec.CPU.DeepCopy(), preset.Spec.Memory.DeepCopy()
		use.CPU.Mul(n)
		use.Memory.Mul(n)
	}
	return use
}

// Used adds up what a project's databases take, leaving out the one named except.
func Used(ctx context.Context, reader client.Reader, project, except string) (Amounts, error) {
	return used(ctx, reader, except, client.InNamespace(Namespace(project)))
}

// UsedByAll adds up what the databases of every project take.
func UsedByAll(ctx context.Context, reader client.Reader) (Amounts, error) {
	return used(ctx, reader, "")
}

// Usage returns the amounts in the form the history has.
func (a Amounts) Usage() history.Usage {
	return history.Usage{Databases: a.Databases, CPUMillis: a.CPU.MilliValue(), MemoryBytes: a.Memory.Value(), StorageBytes: a.Storage.Value()}
}

func used(ctx context.Context, reader client.Reader, except string, in ...client.ListOption) (Amounts, error) {
	var total Amounts
	var databases v1alpha1.DatabaseList
	if err := reader.List(ctx, &databases, in...); err != nil {
		return total, err
	}
	var presets v1alpha1.ComputePresetList
	if err := reader.List(ctx, &presets); err != nil {
		return total, err
	}
	byName := map[string]*v1alpha1.ComputePreset{}
	for i := range presets.Items {
		byName[presets.Items[i].Name] = &presets.Items[i]
	}
	for i := range databases.Items {
		db := &databases.Items[i]
		if db.Name == except {
			continue
		}
		preset := byName[db.Spec.Preset]
		if preset == nil {
			return total, fmt.Errorf("the compute preset %q of database %q does not exist", db.Spec.Preset, db.Name)
		}
		total.Add(Use(db, preset))
	}
	return total, nil
}

// Effective fills in the installation's defaults. It copies them: a Quantity changes when it is
// printed, and the defaults are shared by everything that runs at once.
func Effective(quota, defaults v1alpha1.Quota) v1alpha1.Quota {
	if quota.CPU == nil {
		quota.CPU = copied(defaults.CPU)
	}
	if quota.Memory == nil {
		quota.Memory = copied(defaults.Memory)
	}
	if quota.Storage == nil {
		quota.Storage = copied(defaults.Storage)
	}
	if quota.Databases == nil {
		quota.Databases = defaults.Databases
	}
	return quota
}

func copied(q *resource.Quantity) *resource.Quantity {
	if q == nil {
		return nil
	}
	c := q.DeepCopy()
	return &c
}

// Exceeds says which limits a change goes over, with the amounts, or nothing. others is what
// the project's other databases use; before and after are this one's. Only what a change adds
// is checked, so that a project over a lowered limit can still make itself smaller.
func Exceeds(limits v1alpha1.Quota, others, before, after Amounts) string {
	var over []string
	check := func(name string, limit *resource.Quantity, others, before, after resource.Quantity) {
		if limit == nil || after.Cmp(before) <= 0 {
			return
		}
		total := others.DeepCopy()
		total.Add(after)
		if total.Cmp(*limit) <= 0 {
			return
		}
		more, available := after.DeepCopy(), limit.DeepCopy()
		more.Sub(before)
		available.Sub(others)
		available.Sub(before)
		if available.Sign() < 0 {
			available = resource.Quantity{}
		}
		over = append(over, fmt.Sprintf("%s: %s requested, %s available of %s", name, more.String(), available.String(), limit.String()))
	}
	check("CPU", limits.CPU, others.CPU, before.CPU, after.CPU)
	check("memory", limits.Memory, others.Memory, before.Memory, after.Memory)
	check("storage", limits.Storage, others.Storage, before.Storage, after.Storage)
	if limits.Databases != nil {
		n := func(i int64) resource.Quantity { return *resource.NewQuantity(i, resource.DecimalSI) }
		limit := n(int64(*limits.Databases))
		check("databases", &limit, n(others.Databases), n(before.Databases), n(after.Databases))
	}
	return strings.Join(over, "; ")
}
