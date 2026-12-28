package supervisor

import (
	"context"
	"errors"
	"fmt"

	"github.com/mickey-kras/llm-workload-supervisor/internal/control"
	"github.com/mickey-kras/llm-workload-supervisor/internal/modelcheck"
	gpuruntime "github.com/mickey-kras/llm-workload-supervisor/internal/runtime"
	"github.com/mickey-kras/llm-workload-supervisor/internal/store"
)

// ErrModelRefused marks a start that the model check gate refused before
// any change: the current workload keeps running and nothing was written.
// The check again in the start step keeps the usual transition failure.
var ErrModelRefused = errors.New("start refused by the model check before any change")

// refuseModelCheckFirst is refuseModelCheck before any change. A refusal by
// the stored result is marked ErrModelRefused; a result that cannot be
// read keeps its error.
func (c *Controller) refuseModelCheckFirst(ctx context.Context, target control.Workload, startsNothing bool) error {
	err := c.refuseModelCheck(ctx, target, startsNothing)
	if errors.Is(err, modelcheck.ErrLaunchRefused) {
		return fmt.Errorf("%w: %w", ErrModelRefused, err)
	}
	return err
}

// refuseModelCheck is the model check gate for a new launch. Switch,
// ownership changes and activation run it before any side effect, so a
// refused launch has no effect. Transitions that start nothing skip it: a
// verify-only recovery, an ownership transfer that keeps the running
// workload, and a switch to the workload that already runs. The start step
// checks again before it starts a target.
//
// A vLLM workload's stored result is keyed by workload ID and must allow the
// launch (see modelcheck.Record.AllowLaunch). An unreadable result blocks the
// launch, as does a missing one: the operator runs llm-setup model-check
// before the first launch.
func (c *Controller) refuseModelCheck(ctx context.Context, target control.Workload, startsNothing bool) error {
	p, ok := c.config.Catalog.Catalog.Profile(target)
	if startsNothing || !ok || p.NativeModel == nil {
		return nil
	}
	record, err := c.store.ModelCheck(ctx, string(p.ID))
	if errors.Is(err, store.ErrNoModelCheck) && p.NativeModel.Owned == nil {
		return gpuruntime.UnitError(p, fmt.Errorf("%w: setup cannot check the model files of an adopted vLLM service; set it up as a supervisor-managed launch", modelcheck.ErrLaunchRefused))
	}
	if errors.Is(err, store.ErrNoModelCheck) {
		return gpuruntime.UnitError(p, fmt.Errorf("%w: no model check result; run the model checks in setup", modelcheck.ErrLaunchRefused))
	}
	if err != nil {
		return gpuruntime.UnitError(p, fmt.Errorf("read the model check result: %w", err))
	}
	if p.HasLlama() {
		return c.refuseLlamaModelCheck(p, record)
	}
	root := ""
	var view []string
	compat := false
	if o := p.NativeModel.Owned; o != nil {
		root, view, compat = o.ModelPath, o.ViewFiles(), o.TokenizerCompat
	}
	if err := record.AllowLaunchRecord(root, p.NativeModel.ChatTemplateSHA256, view, compat); err != nil {
		return gpuruntime.UnitError(p, err)
	}
	if err := c.modelFilesUnchanged(record, view != nil); err != nil {
		return gpuruntime.UnitError(p, err)
	}
	return nil
}

// refuseLlamaModelCheck is the gate for a llama-server launch: the result
// must be for the GGUF file and the chat template of the launch, and those
// files must be unchanged. llama-server reads no other file of the folder.
func (c *Controller) refuseLlamaModelCheck(p control.WorkloadProfile, record modelcheck.Record) error {
	n := p.NativeModel
	if err := record.AllowLlamaLaunchRecord(n.Owned.ModelPath, n.ChatTemplateSHA256, n.Owned.Llama.File, n.ChatTemplate != ""); err != nil {
		return gpuruntime.UnitError(p, err)
	}
	if err := c.modelFilesUnchanged(record, true); err != nil {
		return gpuruntime.UnitError(p, err)
	}
	return nil
}
