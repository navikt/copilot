package feedback

// allowedPages holds every route template derived from apps/my-copilot/src/app
// (excluding /admin/*). Only route templates are accepted — never raw URLs,
// concrete dynamic slugs or query strings.
var allowedPages = map[string]struct{}{
	"/":                                     {},
	"/abonnement":                           {},
	"/cplt":                                 {},
	"/cplt/windows":                         {},
	"/en/news":                              {},
	"/en/news/[slug]":                       {},
	"/fleet":                                {},
	"/fleet/admin":                          {},
	"/fleet/agenter":                        {},
	"/fleet/runtime":                        {},
	"/fleet/agenter/[namespace]/[name]":     {},
	"/fleet/app-tilgang":                    {},
	"/fleet/app-tilgang/[namespace]/ny":     {},
	"/fleet/app-tilgang/[namespace]/[name]": {},
	"/fleet/app-tilgang/[namespace]/[name]/endre": {},
	"/fleet/godkjenning":                          {},
	"/fleet/katalog":                              {},
	"/fleet/pause":                                {},
	"/fleet/mcp-servere/[namespace]/[name]":       {},
	"/fleet/mcp-servere/[namespace]/[name]/endre": {},
	"/fleet/registrer":                            {},
	"/fleet/ruter/[namespace]/[name]":             {},
	"/innsikt":                                    {},
	"/innsikt/bruk":                               {},
	"/innsikt/forbruk":                            {},
	"/innsikt/lokale-modeller":                    {},
	"/innsikt/lokale-modeller/resultater":         {},
	"/innsikt/nav-pilot":                          {},
	"/innsikt/team":                               {},
	"/innsikt/team/rapport":                       {},
	"/innsikt/tilpasninger":                       {},
	"/innsikt/trender":                            {},
	"/innsikt/undersokelser":                      {},
	"/innsikt/undersokelser/[id]":                 {},
	"/innsikt/undersokelser/serie/[series]":       {},
	"/kom-i-gang":                                 {},
	"/ma-vite":                                    {},
	"/mcp":                                        {},
	"/mcp/bruke":                                  {},
	"/mcp/fleet-gateway":                          {},
	"/mcp/referanse":                              {},
	"/mcp/servere/[name]":                         {},
	"/mcp/tilby-server":                           {},
	"/mcp/tilby-server/retningslinjer":            {},
	"/mcp/tilby-server/vanlige-sporsmal":          {},
	"/min-side/budsjett":                          {},
	"/modeller":                                   {},
	"/nav-pilot":                                  {},
	"/nav-pilot/agentpakker":                      {},
	"/nav-pilot/agentpakker/referanse":            {},
	"/nav-pilot/forklaring":                       {},
	"/nav-pilot/forklaring/arkitektur":            {},
	"/nav-pilot/forklaring/lokal-modell":          {},
	"/nav-pilot/forklaring/personvern":            {},
	"/nav-pilot/forklaring/planlegging":           {},
	"/nav-pilot/forklaring/sandkassen":            {},
	"/nav-pilot/guider":                           {},
	"/nav-pilot/guider/[slug]":                    {},
	"/nav-pilot/guider/cplt-feilmeldinger":        {},
	"/nav-pilot/guider/cplt-flere-repoer":         {},
	"/nav-pilot/guider/cplt-git":                  {},
	"/nav-pilot/guider/cplt-gradle":               {},
	"/nav-pilot/guider/cplt-nettverk":             {},
	"/nav-pilot/guider/cplt-node":                 {},
	"/nav-pilot/guider/cplt-oppsett":              {},
	"/nav-pilot/guider/feilsoking":                {},
	"/nav-pilot/guider/installere-og-oppgradere":  {},
	"/nav-pilot/guider/kom-i-gang":                {},
	"/nav-pilot/guider/lokal":                     {},
	"/nav-pilot/guider/mcp-gjennom-cplt":          {},
	"/nav-pilot/guider/synkronisere":              {},
	"/nav-pilot/guider/tilpasse":                  {},
	"/nav-pilot/guider/worktrees":                 {},
	"/nav-pilot/klienter":                         {},
	"/nav-pilot/lokal":                            {},
	"/nav-pilot/lokal/decide":                     {},
	"/nav-pilot/lokal/egen-server":                {},
	"/nav-pilot/referanse":                        {},
	"/nav-pilot/referanse/cplt-begrensninger":     {},
	"/nav-pilot/undersokelse":                     {},
	"/nyheter/[slug]":                             {},
	"/nyheter/undersokelsen-hosten-2026":          {},
	"/nyheter/utviklerundersokelsen-2026":         {},
	"/ordbok":                                     {},
	"/ordliste":                                   {},
	"/personvern":                                 {},
	"/praksis":                                    {},
	"/praksis/eierskap":                           {},
	"/praksis/guide/[slug]":                       {},
	"/priser":                                     {},
	"/reisen":                                     {},
	"/retningslinjer":                             {},
	"/tilgjengelighet":                            {},
	"/verktoy":                                    {},
	"/videos/[id]":                                {},
}

func isBudgetTip(page, item string) bool {
	return page == "/min-side/budsjett" && (item == "more-activity" || item == "opus" || item == "ask-mode" || item == "near-limit")
}

// allowedItems holds the fixed item values accepted alongside a page template.
// Empty string means page-level feedback (no specific item).
var allowedItems = map[string]struct{}{
	"": {},
	// Budget coaching tips (apps/my-copilot/src/lib/budget-coaching.ts)
	"more-activity": {},
	"opus":          {},
	"ask-mode":      {},
	"near-limit":    {},
	// Practice guides (apps/my-copilot/src/app/(nb)/praksis/data.ts)
	"kom-i-gang":                     {},
	"velge-riktig-verktoy":           {},
	"skrive-presise-prompts":         {},
	"lese-og-forsta-kode":            {},
	"styrker-og-farer":               {},
	"skrive-og-kjore-tester":         {},
	"gjennomfore-code-review":        {},
	"feilsoking":                     {},
	"forberede-prosjektet":           {},
	"skreddersy-med-skills-og-rules": {},
	"orkestrere-agenter":             {},
	"redusere-token-bruk":            {},
	"nyttige-ressurser":              {},
}

// IsAllowedPage reports whether page is an allowlisted route template.
func IsAllowedPage(page string) bool {
	_, ok := allowedPages[page]
	return ok
}

// IsAllowedItem reports whether item is an allowlisted item identifier.
func IsAllowedItem(item string) bool {
	_, ok := allowedItems[item]
	return ok
}
