package normalize

import (
	"errors"
	"fmt"
	"strings"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// HelmHookAnnotation marks a Helm hook. Helm runs a hook at a point of the
// release (pre-install, post-upgrade, test, ...). Flux and kubectl apply see
// a normal resource and apply it once, with the other resources. Argo CD
// runs a resource with this annotation as a sync hook (except crd-install),
// whatever the source type.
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

// ErrRejectedSecret is returned by Process together with ErrRejectedKind
// if a core/v1 Secret is among the rejected resources.
var ErrRejectedSecret = errors.New("a Secret belongs into git encrypted (SOPS) or not at all (an external secret operator)")

// helmHookHint follows the warnings of HelmHooksWarn, once per Process.
const helmHookHint = "Flux and kubectl apply Helm hooks like normal resources; --helm-hooks=drop, fail or keep (keep for Argo CD, which runs them as hooks)"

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
		c.helmHooksOrigin = "helmHooks: " + string(h) + " in " + name
	}

	return c, nil
}

// helmHooks returns the effective mode and where it comes from, for
// messages: HelmHooks, else the one of the config, else HelmHooksKeep.
func (o *Options) helmHooks() (HelmHooks, string) {
	if o.HelmHooks != "" {
		return o.HelmHooks, "--helm-hooks=" + string(o.HelmHooks)
	}

	if h := o.Config.HelmHooks(); h != "" {
		return h, o.Config.helmHooksOrigin
	}

	return HelmHooksKeep, ""
}

// validateRejects checks HelmHooks and the globs of RejectKinds. With
// HelmHooksFail it rejects setting the annotation HelmHookAnnotation
// (SetAnnotations, setMetadata): that happens after the check.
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

	mode, origin := o.helmHooks()
	if mode != HelmHooksFail {
		return nil
	}

	if _, ok := o.SetAnnotations[HelmHookAnnotation]; ok {
		return fmt.Errorf("set annotation %s and %s are mutually exclusive: the annotation is set after the check", HelmHookAnnotation, origin)
	}

	if o.Config == nil {
		return nil
	}

	for _, rule := range o.Config.setMetadataRules {
		if _, ok := rule.annotations[HelmHookAnnotation]; ok {
			return fmt.Errorf("%s sets the annotation %s, which %s cannot check: it is set after the check", rule.Origin, HelmHookAnnotation, origin)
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
	mode, origin := o.helmHooks()
	if mode != HelmHooksDrop {
		return Skip{}
	}

	types, ok := helmHookTypes(item)
	if !ok {
		return Skip{}
	}

	return Skip{Reason: origin + ": Helm hook", Detail: types}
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

// rejection is a kept resource that RejectKinds or HelmHooksFail rejects.
type rejection struct {
	resource Resource
	// kindOrigin is the rule of the rejected kind, or "".
	kindOrigin string
	// hook is the reason of HelmHooksFail, or "".
	hook string
}

// checkRejected checks the candidates that no filter drops for rejected
// kinds and Helm hooks, before normalization changes them. Explain records
// the reason in Explanation.Rejected instead of failing; with
// RejectedAsWarnings they are warnings.
func (o *Options) checkRejected(candidates []candidate) error {
	mode, origin := o.helmHooks()
	if !o.checksRejected(mode) {
		return nil
	}

	var (
		rejections []rejection
		explaining bool
		warned     bool
	)

	for _, c := range candidates {
		r := c.resource
		if o.SkipReason(r.Unstructured(), r.Namespaced()).Reason != "" {
			continue
		}

		rej := rejection{resource: r, kindOrigin: o.rejectedKindOrigin(r.Unstructured())}

		var warnedHook bool

		rej.hook, warnedHook = o.checkHelmHook(r, mode, origin)
		warned = warned || warnedHook

		if c.explanation != nil {
			explaining = true
			c.explanation.Rejected = strings.Trim(rej.kindOrigin+"; "+rej.hook, "; ")
		}

		if rej.kindOrigin != "" || rej.hook != "" {
			rejections = append(rejections, rej)
		}
	}

	if warned {
		o.warnf("%s", helmHookHint)
	}

	if explaining {
		return nil
	}

	return o.rejectedError(rejections)
}

// checkHelmHook checks r if it is a Helm hook: with HelmHooksFail it
// returns the reason of the rejection, with HelmHooksWarn it warns and
// reports that it did.
func (o *Options) checkHelmHook(r Resource, mode HelmHooks, origin string) (string, bool) {
	types, ok := helmHookTypes(r.Unstructured())
	if !ok {
		return "", false
	}

	switch mode {
	case HelmHooksWarn:
		o.warnf("Helm hook %s: %s", types, r.RelPath())

		return "", true
	case HelmHooksFail:
		return origin + ": Helm hook " + types, false
	case HelmHooksKeep, HelmHooksDrop:
	}

	return "", false
}

// checksRejected reports whether checkRejected has anything to check.
func (o *Options) checksRejected(mode HelmHooks) bool {
	return len(o.RejectKinds) > 0 || o.Config != nil && len(o.Config.rejectKinds) > 0 || mode == HelmHooksWarn || mode == HelmHooksFail
}

// rejectedError returns the error for the rejected resources, or passes
// them to Warn with RejectedAsWarnings.
func (o *Options) rejectedError(rejections []rejection) error {
	var (
		hooks, kinds []string
		secret       bool
	)

	for _, rej := range rejections {
		if rej.hook != "" {
			hooks = append(hooks, fmt.Sprintf("%s (%s)", describe(rej.resource), rej.hook))
		}

		if rej.kindOrigin != "" {
			kinds = append(kinds, fmt.Sprintf("%s (%s)", describe(rej.resource), rej.kindOrigin))
			secret = secret || isSecret(rej.resource.Unstructured())
		}

		if o.RejectedAsWarnings {
			// The path, not the source: both sides of a diff warn once.
			o.warnf("rejected: %s (%s)", rej.resource.RelPath(), strings.Trim(rej.kindOrigin+"; "+rej.hook, "; "))
		}
	}

	if o.RejectedAsWarnings {
		return nil
	}

	var errs []error

	if len(hooks) > 0 {
		errs = append(errs, fmt.Errorf("%w:\n  %s", ErrHelmHook, strings.Join(hooks, "\n  ")))
	}

	if len(kinds) > 0 {
		errs = append(errs, fmt.Errorf("%w:\n  %s", ErrRejectedKind, strings.Join(kinds, "\n  ")))
	}

	if secret {
		errs = append(errs, ErrRejectedSecret)
	}

	return errors.Join(errs...)
}

// isSecret reports whether the item is a core/v1 Secret.
func isSecret(item *unstructured.Unstructured) bool {
	gvk := item.GroupVersionKind()

	return gvk.Group == "" && gvk.Kind == kindSecret
}
