# Runtime Skills

This directory holds the 8 runtime skills registered in Agent Registry (`global`) and discovered dynamically by `portfolio-copilot-agent` at runtime.

## Skills Catalog

| Skill | Purpose |
|---|---|
| [`goals-onboarding/`](goals-onboarding/) | Guides onboarding interviews, maps risk tolerance, and produces active IPS and liabilities snapshots. |
| [`portfolio-analysis/`](portfolio-analysis/) | Evaluates current portfolio holdings against active IPS target bands and computes drift. |
| [`action-drafting/`](action-drafting/) | Drafts compliant rebalancing orders within concentration limits and exclusion rules. |
| [`spending-analysis/`](spending-analysis/) | Analyzes user-scoped checking transactions for savings rate, reserve months, and anomalies. |
| [`research/`](research/) | Gathers external market context with strict data isolation. |
| [`reviewer/`](reviewer/) | Independently audits proposed trades against active IPS rules, holdings, and concentration limits. |
| [`equity-research/`](equity-research/) | Evaluates single-stock valuation using SEC EDGAR XBRL fundamentals and market quotes (read-only). |
| [`suitability/`](suitability/) | Combines equity valuation with the active IPS and holdings into an advisory buy/add/hold/trim/avoid recommendation. |

## Skill Manifests

Each skill directory includes a `SKILL.md` with YAML frontmatter and a sibling `manifest.json` declaring its `id`, `summary`, inputs, outputs, and compliance metadata:

```json
{
  "id": "action-drafting",
  "summary": "Drafts a single compliant rebalancing trade from portfolio drift and the active policy.",
  "applies_when": "The user asks to rebalance, trade, buy, sell, or act on portfolio drift.",
  "requires": ["drift_report", "active_ips", "holdings"],
  "optional": ["research_briefs"],
  "produces": ["proposed_action"],
  "parallelizable": false
}
```

CI validates frontmatter, manifest `id` presence, and absence of `TODO` markers on changes under `skills/` (see `.github/workflows/skill-evals.yml`).

## Registration and Lifecycle

Register or update all skills in Agent Registry:

```bash
make register-skills
```

To test live skill revocation and restoration without redeploying containers:

```bash
./scripts/revoke_skill.sh research
./scripts/restore_skill.sh research
```
