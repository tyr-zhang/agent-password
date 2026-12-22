package cli

import "path/filepath"

func cmdVaultExport(c *Context) int {
	if !c.ExplicitVault {
		return c.Fail(1, c.T("vault export requires --vault <name>"))
	}
	out := c.String("output", "")
	if out == "" {
		return c.Fail(1, c.T("flag --output is required"))
	}
	abs, err := filepath.Abs(out)
	if err != nil {
		return c.Fail(1, err.Error())
	}
	result, e := callDaemon("vault.export", map[string]any{
		"output":     abs,
		"with_audit": c.Bool("with-audit"), "with_known_hosts": c.Bool("with-known-hosts"),
		"force": c.Bool("force"),
	})
	if e != nil {
		return emit(c, result, e)
	}
	return emit(c, translateNote(c, result), nil)
}

func cmdVaultDelete(c *Context) int {
	if !c.ExplicitVault {
		return c.Fail(1, c.T("vault delete requires --vault <name>"))
	}
	if !c.Bool("yes") {
		return c.Fail(1, c.T("vault delete requires --yes"))
	}
	result, e := callDaemon("vault.delete", map[string]any{
		"yes": true, "hard": c.Bool("hard"),
	})
	if e != nil {
		return emit(c, result, e)
	}
	return emit(c, translateNote(c, result), nil)
}

func cmdVaultImport(c *Context) int {
	from := c.String("from", "")
	if from == "" {
		return c.Fail(1, c.T("flag --from is required"))
	}
	abs, err := filepath.Abs(from)
	if err != nil {
		return c.Fail(1, err.Error())
	}
	args := map[string]any{"from": abs}
	if as := c.String("as", ""); as != "" {
		args["as"] = as
	}
	result, e := callDaemon("vault.import", args)
	if e != nil {
		return emit(c, result, e)
	}
	return emit(c, translateNote(c, result), nil)
}

// translateNote renders the daemon's canonical English note without changing
// any machine-readable field. The note is a variable, so the i18n coverage
// test cannot see it; its translations are added to the catalog explicitly.
func translateNote(c *Context, result map[string]any) map[string]any {
	note, ok := result["note"].(string)
	if !ok {
		return result
	}
	out := make(map[string]any, len(result))
	for k, v := range result {
		out[k] = v
	}
	out["note"] = c.T(note)
	return out
}
