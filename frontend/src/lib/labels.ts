/** Display names for Claude Code permission modes. */
export const permissionLabels: Record<string, string> = {
  default: "Ask before acting",
  acceptEdits: "Auto-accept edits",
  auto: "Auto (Claude decides)",
  plan: "Plan only",
  bypassPermissions: "Bypass permissions",
};

/** Display names for effort levels. */
export const effortLabels: Record<string, string> = {
  low: "Low effort",
  medium: "Medium effort",
  high: "High effort",
  xhigh: "Extra high effort",
  max: "Max effort",
};
