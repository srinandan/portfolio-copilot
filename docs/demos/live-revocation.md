# Live Skill Revocation Demo

Revoking a skill in Agent Registry removes it from `portfolio-copilot-agent`'s next planning turn without restarting or redeploying Cloud Run containers. See [ADR-0006](../adr/0006-agent-registry-api-alignment.md) for the `targetState` mechanism.

## Prerequisites

- All 8 skills registered in Agent Registry (`make register-skills`).
- `portfolio-copilot-agent` and `portfolio-copilot-frontend` deployed (`make deploy`).
- `PROJECT_ID` configured via `gcloud config get-value project`.

## Steps

1. Ask Portfolio Copilot a prompt that uses the `research` skill (for example, `"Research AAPL earnings and current portfolio exposure"`). Confirm the agent discovers and stages `private-research`.
2. Disable the skill in Agent Registry:
   ```bash
   ./scripts/revoke_skill.sh research
   ```
3. Verify its state is disabled:
   ```bash
   gcloud alpha agent-registry skills describe private-research \
     --project="${PROJECT_ID}" --location=global --format='value(targetState)'
   ```
4. Submit the same prompt again. On the next turn, `portfolio-copilot-agent` queries Agent Registry, sees that `private-research` is no longer active, and routes around it without crashing or restarting.
5. Restore the skill when finished:
   ```bash
   ./scripts/restore_skill.sh research
   ```

## Troubleshooting

- **Skill missing before revocation:** Register skills with `make register-skills` and verify `gcloud alpha agent-registry skills list --location=global`.
- **Skill still appears after revocation:** Wait a few seconds for Agent Registry propagation and confirm `targetState` is `TARGET_STATE_DISABLED`.
