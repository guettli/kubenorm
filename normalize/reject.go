package normalize

import (
	"errors"
	"fmt"
	"strings"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// HelmHookAnnotation marks a Helm hook. Helm runs a hook at a point of the
// release (pre-install, post-upgrade, test, ...); Flux, Argo CD's kubectl
// mode and kubectl apply see a normal resource and apply it once, with the
// other resources.
const HelmHookAnnotation = "helm.sh/hook"

// HelmHooks tells Process what to do with Helm hooks, the resources with
// the annotation HelmHookAnnotation (whatever its value: pre-install, test,
// the crd-install of Helm 2, ...).
type HelmHooks string

const (
	// HelmHooksKeep keeps hooks like other resources, without a warning.
	HelmHooksKeep HelmHooks = "keep"
	// HelmHooksWarn keeps hooks and passes a warning per hook to Warn.
	HelmHooksWarn HelmHooks = "warn"
	// HelmHooksFail makes a hook an error (ErrHelmHook).
	HelmHooksFail HelmHooks = "fail"
	// HelmHooksDrop drops hooks like a filter does.
	HelmHooksDrop HelmHooks = "drop"
)

// ParseHelmHooks parses "keep", "warn", "fail" or "drop".
func ParseHelmHooks(s string) (HelmHooks, error) {
	h := HelmHooks(strings.TrimSpace(s))
	switch h {
	case HelmHooksKeep, HelmHooksWarn, HelmHooksFail, HelmHooksDrop:
		return h, nil
	default:
		return "", fmt.Errorf("invalid helm hooks mode %q: want warn, fail, drop or keep", s)
	}
}

// ErrHelmHook is returned by Process with HelmHooksFail for Helm hooks
// that no filter drops.
var ErrHelmHook = errors.New("resources with the annotation " + HelmHookAnnotation + " (Helm hooks), which Flux and kubectl apply like normal resources")

// ErrRejectedKind is returned by Process for resources of a kind of
// RejectKinds (or rejectKinds of the config) that no filter drops.
var ErrRejectedKind = errors.New("resources of a rejected kind")

// rejectKind is a kind glob of rejectKinds, with the config it is from.
type rejectKind struct {
	pattern string
	origin  string
}

// HelmHooks returns the helmHooks mode of the config files, the last one
// that sets it, or "" if none does.
func (c *Config) HelmHooks() HelmHooks {
	if c == nil {
		return ""
	}

	return c.helmHooks
}

// withRejectRules sets rejectKinds and helmHooks of the config file name
// in c.
func withRejectRules(name string, file configFile, c *Config) (*Config, error) {
	for idx, pattern := range file.RejectKinds {
		pattern = strings.TrimSpace(pattern)

		err := validateGlobPattern(pattern)
		if err != nil || pattern == "" {
			return nil, fmt.Errorf("invalid rejectKinds[%d] in %s: want a kind glob, got %q", idx+1, name, pattern)
		}

		c.rejectKinds = append(c.rejectKinds, rejectKind{pattern: pattern, origin: "rejectKinds in " + name})
	}

	if file.HelmHooks != "" {
		h, err := ParseHelmHooks(file.HelmHooks)
		if err != nil {
			return nil, fmt.Errorf("invalid helmHooks in %s: %w", name, err)
		}

		c.helmHooks = h
	}

	return c, nil
}

// helmHooks returns the effective mode: HelmHooks, else the one of the
// config, else HelmHooksKeep.
func (o *Options) helmHooks() HelmHooks {
	if o.HelmHooks != "" {
		return o.HelmHooks
	}

	if h := o.Config.HelmHooks(); h != "" {
		return h
	}

	return HelmHooksKeep
}

// validateRejects checks HelmHooks and the globs of RejectKinds.
func (o *Options) validateRejects() error {
	if o.HelmHooks != "" {
		_, err := ParseHelmHooks(string(o.HelmHooks))
		if err != nil {
			return err
		}
	}

	for _, pattern := range o.RejectKinds {
		err := validateGlobPattern(pattern)
		if err != nil {
			return fmt.Errorf("invalid reject kind glob %q: %w", pattern, err)
		}
	}

	return nil
}

// helmHookTypes returns the value of the annotation HelmHookAnnotation,
// normalized to "type,type", and whether the item is a hook.
func helmHookTypes(item *unstructured.Unstructured) (string, bool) {
	value, ok := item.GetAnnotations()[HelmHookAnnotation]
	if !ok {
		return "", false
	}

	var types []string

	for t := range strings.SplitSeq(value, ",") {
		if t = strings.TrimSpace(t); t != "" {
			types = append(types, t)
		}
	}

	if len(types) == 0 {
		return `""`, true
	}

	return strings.Join(types, ","), true
}

// helmHookSkip returns the Skip of HelmHooksDrop for a hook, or "".
func (o *Options) helmHookSkip(item *unstructured.Unstructured) Skip {
	if o.helmHooks() != HelmHooksDrop {
		return Skip{}
	}

	types, ok := helmHookTypes(item)
	if !ok {
		return Skip{}
	}

	return Skip{Reason: "--helm-hooks=drop: Helm hook", Detail: types}
}

// rejectedKindOrigin returns why RejectKinds or rejectKinds of the config
// reject the item, or "".
func (o *Options) rejectedKindOrigin(item *unstructured.Unstructured) string {
	kind := item.GetKind()

	for _, pattern := range o.RejectKinds {
		if matchGlob(pattern, kind) {
			return "--reject-kinds " + pattern
		}
	}

	if o.Config == nil {
		return ""
	}

	for _, k := range o.Config.rejectKinds {
		if matchGlob(k.pattern, kind) {
			return k.origin + ": " + k.pattern
		}
	}

	return ""
}

// checkRejected checks the candidates that no filter drops for rejected
// kinds and Helm hooks, before normalization changes them. Explain records
// the reason in Explanation.Rejected instead of failing.
func (o *Options) checkRejected(candidates []candidate) error {
	mode := o.helmHooks()
	if len(o.RejectKinds) == 0 && (o.Config == nil || len(o.Config.rejectKinds) == 0) && (mode == HelmHooksKeep || mode == HelmHooksDrop) {
		return nil
	}

	var (
		rejected, hooks []string
		explaining      bool
	)

	for _, c := range candidates {
		r := c.resource
		if o.SkipReason(r.Unstructured(), r.Namespaced()).Reason != "" {
			continue
		}

		kindOrigin, hookTypes := o.rejectReasons(r, mode)

		if kindOrigin != "" {
			rejected = append(rejected, fmt.Sprintf("%s (%s)", describe(r), kindOrigin))
		}

		if hookTypes != "" {
			hooks = append(hooks, fmt.Sprintf("%s (%s)", describe(r), hookTypes))
		}

		if c.explanation != nil {
			explaining = true
			c.explanation.Rejected = joinRejectReasons(kindOrigin, hookTypes)
		}
	}

	if explaining {
		return nil
	}

	var errs []error

	if len(hooks) > 0 {
		errs = append(errs, fmt.Errorf("%w:\n  %s", ErrHelmHook, strings.Join(hooks, "\n  ")))
	}

	if len(rejected) > 0 {
		errs = append(errs, fmt.Errorf("%w:\n  %s", ErrRejectedKind, strings.Join(rejected, "\n  ")))
	}

	return errors.Join(errs...)
}

// rejectReasons returns why the kept resource r is rejected: the origin of
// the matching reject kind, and the hook types if it is a Helm hook and mode
// is HelmHooksFail; "" if not. With HelmHooksWarn it warns about a hook.
func (o *Options) rejectReasons(r Resource, mode HelmHooks) (string, string) {
	item := r.Unstructured()
	kindOrigin := o.rejectedKindOrigin(item)

	types, isHook := helmHookTypes(item)
	if !isHook {
		return kindOrigin, ""
	}

	switch mode {
	case HelmHooksWarn:
		o.warnf("Helm hook %s: %s is kept as a normal resource, which Flux and kubectl apply once, with the others (--helm-hooks: drop, fail or keep)", types, describe(r))
	case HelmHooksFail:
		return kindOrigin, types
	case HelmHooksKeep, HelmHooksDrop:
	}

	return kindOrigin, ""
}

// joinRejectReasons returns Explanation.Rejected.
func joinRejectReasons(kindOrigin, hookTypes string) string {
	var reasons []string

	if kindOrigin != "" {
		reasons = append(reasons, kindOrigin)
	}

	if hookTypes != "" {
		reasons = append(reasons, "--helm-hooks=fail: Helm hook "+hookTypes)
	}

	return strings.Join(reasons, "; ")
}
