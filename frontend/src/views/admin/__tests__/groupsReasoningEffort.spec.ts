import { describe, expect, it } from "vitest";

import {
  createReasoningEffortMappingPair,
  createReasoningEffortMappingRow,
  normalizeReasoningEffortForPlatform,
  normalizeReasoningEffortSourceForPlatform,
  normalizeReasoningEffortMatchType,
  normalizeReasoningEffortOverLimit,
  reasoningEffortMappingsToAPI,
  reasoningEffortMappingsToRows,
  reasoningEffortOptionsForPlatform,
  reasoningEffortSourceOptionsForPlatform,
  reasoningEffortSourceUnknown,
  reasoningEffortTargetOptionsForPlatform,
  reasoningEffortMappingDeny,
  reasoningEffortMappingRemove,
  reasoningEffortOverLimitDeny,
  reasoningEffortOverLimitDowngrade,
  normalizeReasoningEffortTargetForPlatform,
  supportsReasoningEffortPolicyPlatform,
  validateReasoningEffortMappings,
} from "../groupsReasoningEffort";

describe("groupsReasoningEffort", () => {
  it("provides fixed effort choices plus presets, unknown fallback, and remove/deny targets", () => {
    const expected = [
      "minimal",
      "low",
      "medium",
      "high",
      "xhigh",
      "max",
      "ultra",
    ];
    const expectedSources = [
      "none",
      "disabled",
      "off",
      ...expected,
      reasoningEffortSourceUnknown,
    ];
    for (const platform of ["openai", "composite"] as const) {
      expect(
        reasoningEffortOptionsForPlatform(platform).map(
          (option) => option.value,
        ),
      ).toEqual(expected);
      expect(
        reasoningEffortSourceOptionsForPlatform(platform).map(
          (option) => option.value,
        ),
      ).toEqual(expectedSources);
      expect(
        reasoningEffortTargetOptionsForPlatform(platform).map(
          (option) => option.value,
        ),
      ).toEqual([
        ...expected,
        reasoningEffortMappingRemove,
        reasoningEffortMappingDeny,
      ]);
      expect(supportsReasoningEffortPolicyPlatform(platform)).toBe(true);
    }
    expect(
      reasoningEffortOptionsForPlatform("anthropic").map(
        (option) => option.value,
      ),
    ).toEqual(["low", "medium", "high", "xhigh", "max"]);
    expect(
      reasoningEffortSourceOptionsForPlatform("anthropic").map(
        (option) => option.value,
      ),
    ).toEqual(expectedSources);
    expect(
      reasoningEffortTargetOptionsForPlatform("anthropic").map(
        (option) => option.value,
      ),
    ).toEqual([
      "low",
      "medium",
      "high",
      "xhigh",
      "max",
      reasoningEffortMappingRemove,
      reasoningEffortMappingDeny,
    ]);
    expect(supportsReasoningEffortPolicyPlatform("anthropic")).toBe(true);

    for (const platform of ["gemini", "antigravity", "grok"] as const) {
      expect(reasoningEffortOptionsForPlatform(platform)).toEqual([]);
      expect(reasoningEffortSourceOptionsForPlatform(platform)).toEqual([]);
      expect(reasoningEffortTargetOptionsForPlatform(platform)).toEqual([]);
      expect(supportsReasoningEffortPolicyPlatform(platform)).toBe(false);
    }
  });

  it("hydrates custom sources, unknown fallback, and remove targets while dropping invalid entries", () => {
    const rows = reasoningEffortMappingsToRows(
      [
        { from: " max ", to: " xhigh " },
        { from: " ULTRA ", to: "high" },
        { from: "disabled", to: "low" },
        { from: "UNKNOWN", to: " REMOVE " },
        { from: "bad/value", to: "high" },
        { from: "high", to: "invalid-target" },
      ],
      "openai",
    );

    expect(rows).toHaveLength(1);
    expect(reasoningEffortMappingsToAPI(rows)).toEqual([
      { from: "max", to: "xhigh" },
      { from: "ultra", to: "high" },
      { from: "disabled", to: "low" },
      { from: reasoningEffortSourceUnknown, to: reasoningEffortMappingRemove },
    ]);
  });

  it("hydrates and validates none only as a mapping source", () => {
    const rows = reasoningEffortMappingsToRows(
      [{ from: " NONE ", to: "low" }],
      "openai",
    );
    expect(reasoningEffortMappingsToAPI(rows)).toEqual([
      { from: "none", to: "low" },
    ]);
    expect(validateReasoningEffortMappings(rows, "openai")).toEqual({});
    expect(normalizeReasoningEffortSourceForPlatform("composite", " NONE ")).toBe("none");

    const invalidTarget = createReasoningEffortMappingRow({
      from: "low",
      to: "none",
    });
    expect(validateReasoningEffortMappings([invalidTarget], "openai")).toEqual({
      [invalidTarget.pairs[0].id]: { to: "unsupportedTo" },
    });
    expect(normalizeReasoningEffortForPlatform("openai", "none")).toBe("");
  });

  it("hydrates and validates deny and remove as mapping targets", () => {
    const rows = reasoningEffortMappingsToRows(
      [
        { from: " xhigh ", to: " DENY " },
        { from: " unknown ", to: " REMOVE " },
      ],
      "openai",
    );
    expect(reasoningEffortMappingsToAPI(rows)).toEqual([
      { from: "xhigh", to: reasoningEffortMappingDeny },
      { from: reasoningEffortSourceUnknown, to: reasoningEffortMappingRemove },
    ]);
    expect(validateReasoningEffortMappings(rows, "openai")).toEqual({});
    expect(normalizeReasoningEffortTargetForPlatform("openai", " Deny ")).toBe(
      reasoningEffortMappingDeny,
    );
    expect(
      normalizeReasoningEffortTargetForPlatform("openai", " Remove "),
    ).toBe(reasoningEffortMappingRemove);
    expect(
      normalizeReasoningEffortTargetForPlatform("anthropic", "remove"),
    ).toBe(reasoningEffortMappingRemove);
    expect(normalizeReasoningEffortForPlatform("openai", "deny")).toBe("");
    expect(normalizeReasoningEffortForPlatform("openai", "remove")).toBe("");
  });

  it("hydrates model scoped mappings", () => {
    const rows = reasoningEffortMappingsToRows(
      [
        {
          from: "max",
          to: "low",
          match_type: "prefix",
          model: " gpt ",
        },
        {
          from: "max",
          to: "medium",
          match_type: "exact",
          model: "gpt-5.4",
        },
      ],
      "openai",
    );

    expect(reasoningEffortMappingsToAPI(rows)).toEqual([
      { from: "max", to: "low", match_type: "prefix", model: "gpt" },
      { from: "max", to: "medium", match_type: "exact", model: "gpt-5.4" },
    ]);
  });

  it("groups multiple request mappings under the same type and model", () => {
    const rows = reasoningEffortMappingsToRows(
      [
        { from: "high", to: "medium", match_type: "prefix", model: "gpt" },
        { from: "xhigh", to: "medium", match_type: "prefix", model: "GPT" },
      ],
      "openai",
    );

    expect(rows).toHaveLength(1);
    expect(rows[0].match_type).toBe("prefix");
    expect(rows[0].model).toBe("gpt");
    expect(rows[0].pairs.map((pair) => pair.from)).toEqual(["high", "xhigh"]);
    expect(reasoningEffortMappingsToAPI(rows)).toEqual([
      { from: "high", to: "medium", match_type: "prefix", model: "gpt" },
      { from: "xhigh", to: "medium", match_type: "prefix", model: "gpt" },
    ]);
  });

  it("omits empty model scopes from the API payload", () => {
    const row = createReasoningEffortMappingRow({
      from: "max",
      to: "low",
      match_type: "prefix",
    });
    expect(reasoningEffortMappingsToAPI([row])).toEqual([
      { from: "max", to: "low" },
    ]);
  });

  it("hydrates suffix mappings", () => {
    const rows = reasoningEffortMappingsToRows(
      [{ from: "max", to: "low", match_type: "suffix", model: " mini " }],
      "openai",
    );
    expect(reasoningEffortMappingsToAPI(rows)).toEqual([
      { from: "max", to: "low", match_type: "suffix", model: "mini" },
    ]);
  });

  it("clears values unsupported by OpenAI or used on another platform", () => {
    expect(normalizeReasoningEffortForPlatform("openai", " MAX ")).toBe("max");
    expect(normalizeReasoningEffortForPlatform("openai", " ULTRA ")).toBe(
      "ultra",
    );
    expect(normalizeReasoningEffortForPlatform("composite", " MAX ")).toBe(
      "max",
    );
    expect(normalizeReasoningEffortForPlatform("composite", " ultra ")).toBe(
      "ultra",
    );
    expect(normalizeReasoningEffortForPlatform("anthropic", "xhigh")).toBe(
      "xhigh",
    );
    expect(normalizeReasoningEffortForPlatform("anthropic", "ultra")).toBe("");
    expect(normalizeReasoningEffortTargetForPlatform("openai", " ULTRA ")).toBe(
      "ultra",
    );
    expect(
      normalizeReasoningEffortTargetForPlatform("anthropic", "ultra"),
    ).toBe("");
    expect(normalizeReasoningEffortForPlatform("anthropic", "minimal")).toBe(
      "",
    );
    expect(normalizeReasoningEffortForPlatform("grok", "max")).toBe("");
    expect(normalizeReasoningEffortForPlatform("openai", "none")).toBe("");

    // Mapping rows with ultra as target are preserved on OpenAI/Composite and dropped on Anthropic.
    const ultraTargetRows = reasoningEffortMappingsToRows(
      [{ from: "high", to: " ULTRA " }],
      "openai",
    );
    expect(reasoningEffortMappingsToAPI(ultraTargetRows)).toEqual([
      { from: "high", to: "ultra" },
    ]);
    expect(
      reasoningEffortMappingsToRows([{ from: "high", to: "ultra" }], "anthropic"),
    ).toEqual([]);
  });

  it("normalizes match type to exact, prefix, suffix, or empty", () => {
    expect(normalizeReasoningEffortMatchType("PREFIX")).toBe("prefix");
    expect(normalizeReasoningEffortMatchType("suffix")).toBe("suffix");
    expect(normalizeReasoningEffortMatchType("exact")).toBe("exact");
    expect(normalizeReasoningEffortMatchType("")).toBe("");
    expect(normalizeReasoningEffortMatchType("wildcard")).toBe("");
  });

  it("requires both sides of every mapping", () => {
    const first = createReasoningEffortMappingRow({ to: "low" });
    const second = createReasoningEffortMappingRow({ from: "max" });

    expect(validateReasoningEffortMappings([first, second])).toEqual({
      [first.id]: { duplicateScope: "duplicateScope" },
      [second.id]: { duplicateScope: "duplicateScope" },
      [first.pairs[0].id]: { from: "fromRequired" },
      [second.pairs[0].id]: { to: "toRequired" },
    });
  });

  it("rejects duplicate source values case insensitively", () => {
    const first = createReasoningEffortMappingRow({ from: "MAX", to: "xhigh" });
    const second = createReasoningEffortMappingRow({ from: " max ", to: "high" });

    expect(validateReasoningEffortMappings([first, second])).toEqual({
      [first.id]: { duplicateScope: "duplicateScope" },
      [second.id]: { duplicateScope: "duplicateScope" },
      [first.pairs[0].id]: { from: "duplicateFrom" },
      [second.pairs[0].id]: { from: "duplicateFrom" },
    });
  });

  it("allows the same source across different model scopes", () => {
    const prefix = createReasoningEffortMappingRow({
      from: "max",
      to: "low",
      match_type: "prefix",
      model: "gpt",
    });
    const exact = createReasoningEffortMappingRow({
      from: "max",
      to: "medium",
      match_type: "exact",
      model: "gpt-5.4",
    });
    const global = createReasoningEffortMappingRow({ from: "max", to: "high" });

    expect(validateReasoningEffortMappings([prefix, exact, global])).toEqual({});
  });

  it("allows multiple request values in one model scope", () => {
    const row = createReasoningEffortMappingRow({
      from: "high",
      to: "medium",
      match_type: "prefix",
      model: "gpt",
    });
    row.pairs.push(
      createReasoningEffortMappingPair({ from: "xhigh", to: "medium" }),
    );

    expect(validateReasoningEffortMappings([row])).toEqual({});
    expect(reasoningEffortMappingsToAPI([row])).toEqual([
      { from: "high", to: "medium", match_type: "prefix", model: "gpt" },
      { from: "xhigh", to: "medium", match_type: "prefix", model: "gpt" },
    ]);
  });

  it("rejects duplicate source values within the same model scope", () => {
    const first = createReasoningEffortMappingRow({
      from: "max",
      to: "low",
      match_type: "prefix",
      model: "GPT",
    });
    const second = createReasoningEffortMappingRow({
      from: "MAX",
      to: "high",
      match_type: "prefix",
      model: " gpt ",
    });

    expect(validateReasoningEffortMappings([first, second])).toEqual({
      [first.id]: { duplicateScope: "duplicateScope" },
      [second.id]: { duplicateScope: "duplicateScope" },
      [first.pairs[0].id]: { from: "duplicateFrom" },
      [second.pairs[0].id]: { from: "duplicateFrom" },
    });
  });

  it("allows empty type and model as a global mapping", () => {
    const row = createReasoningEffortMappingRow({
      from: "max",
      to: "low",
    });
    expect(row.match_type).toBe("");
    expect(row.model).toBe("");
    expect(validateReasoningEffortMappings([row], "openai")).toEqual({});
  });

  it("treats prefix without a model as a global mapping", () => {
    const row = createReasoningEffortMappingRow({
      from: "max",
      to: "low",
      match_type: "prefix",
    });
    expect(validateReasoningEffortMappings([row], "openai")).toEqual({});
    expect(reasoningEffortMappingsToAPI([row])).toEqual([
      { from: "max", to: "low" },
    ]);
  });

  it("accepts valid custom sources and unknown fallback, rejects invalid chars or overlong sources", () => {
    const validRow = createReasoningEffortMappingRow({
      from: " ULTRA ",
      to: "max",
    });
    validRow.pairs.push(
      createReasoningEffortMappingPair({ from: "custom_v2.1-x", to: "high" }),
      createReasoningEffortMappingPair({ from: "unknown", to: "remove" }),
    );
    expect(validateReasoningEffortMappings([validRow], "openai")).toEqual({});
    expect(validateReasoningEffortMappings([validRow], "anthropic")).toEqual(
      {},
    );
    expect(reasoningEffortMappingsToAPI([validRow])).toEqual([
      { from: "ultra", to: "max" },
      { from: "custom_v2.1-x", to: "high" },
      { from: reasoningEffortSourceUnknown, to: reasoningEffortMappingRemove },
    ]);

    const invalidChars = createReasoningEffortMappingRow({
      from: "ultra/high",
      to: "high",
    });
    expect(validateReasoningEffortMappings([invalidChars], "openai")).toEqual({
      [invalidChars.pairs[0].id]: { from: "unsupportedFrom" },
    });

    const tooLong = createReasoningEffortMappingRow({
      from: "a".repeat(65),
      to: "high",
    });
    expect(validateReasoningEffortMappings([tooLong], "openai")).toEqual({
      [tooLong.pairs[0].id]: { from: "unsupportedFrom" },
    });

    const dupUnknown = createReasoningEffortMappingRow({
      from: "*",
      to: "low",
    });
    dupUnknown.pairs.push(
      createReasoningEffortMappingPair({ from: "unknown", to: "remove" }),
    );
    expect(validateReasoningEffortMappings([dupUnknown], "openai")).toEqual({
      [dupUnknown.pairs[0].id]: { from: "duplicateFrom" },
      [dupUnknown.pairs[1].id]: { from: "duplicateFrom" },
    });
  });

  it("normalizes over-limit access control to downgrade or deny", () => {
    expect(normalizeReasoningEffortOverLimit(undefined)).toBe(
      reasoningEffortOverLimitDowngrade,
    );
    expect(normalizeReasoningEffortOverLimit("")).toBe(
      reasoningEffortOverLimitDowngrade,
    );
    expect(normalizeReasoningEffortOverLimit(" downgrade ")).toBe(
      reasoningEffortOverLimitDowngrade,
    );
    expect(normalizeReasoningEffortOverLimit("DENY")).toBe(
      reasoningEffortOverLimitDeny,
    );
    expect(normalizeReasoningEffortOverLimit("block")).toBe(
      reasoningEffortOverLimitDowngrade,
    );
  });
});
