import { flushPromises, mount } from "@vue/test-utils";
import { describe, expect, it, vi } from "vitest";

import ReasoningEffortPolicyFields from "../ReasoningEffortPolicyFields.vue";
import { createReasoningEffortMappingRow } from "@/views/admin/groupsReasoningEffort";

vi.mock("vue-i18n", async () => {
  const actual = await vi.importActual<typeof import("vue-i18n")>("vue-i18n");
  return {
    ...actual,
    useI18n: () => ({ t: (key: string) => key }),
  };
});

describe("ReasoningEffortPolicyFields", () => {
  it("offers none only in the mapping source selector", () => {
    const mapping = createReasoningEffortMappingRow({
      from: "none",
      to: "low",
    });
    const wrapper = mount(ReasoningEffortPolicyFields, {
      props: {
        idPrefix: "edit-group-reasoning",
        platform: "openai",
        maxEffort: "",
        overLimit: "downgrade",
        mappings: [mapping],
      },
      global: {
        stubs: {
          Icon: true,
          Select: {
            props: ["id", "options"],
            template:
              '<div :id="id"><span v-for="option in options" :key="option.value" :data-value="option.value" /></div>',
          },
        },
      },
    });

    const optionValues = (id: string) =>
      wrapper
        .get(`#${id}`)
        .findAll("[data-value]")
        .map((option) => option.attributes("data-value"));

    expect(optionValues("edit-group-reasoning-max-effort")).toContain("ultra");
    expect(optionValues("edit-group-reasoning-max-effort")).not.toContain(
      "none",
    );
    expect(optionValues("edit-group-reasoning-max-effort")).not.toContain(
      "deny",
    );
    expect(optionValues("edit-group-reasoning-max-effort")).not.toContain(
      "remove",
    );
    const fromValues = optionValues(
      `edit-group-reasoning-${mapping.pairs[0].id}-from`,
    );
    expect(fromValues).toEqual(
      expect.arrayContaining(["none", "disabled", "off", "ultra", "*"]),
    );
    expect(fromValues.filter((v) => v === "ultra")).toHaveLength(1);
    expect(fromValues).not.toContain("deny");
    expect(fromValues).not.toContain("remove");
    const toValues = optionValues(
      `edit-group-reasoning-${mapping.pairs[0].id}-to`,
    );
    expect(toValues).toContain("ultra");
    expect(toValues).not.toContain("none");
    expect(toValues).toContain("remove");
    expect(toValues).toContain("deny");
  });

  it("enables searchable creatable custom source entry and normalizes unknown to *", async () => {
    const mapping = createReasoningEffortMappingRow({
      from: "ultra",
      to: "remove",
    });
    const wrapper = mount(ReasoningEffortPolicyFields, {
      props: {
        idPrefix: "edit-group-reasoning",
        platform: "openai",
        maxEffort: "",
        overLimit: "downgrade",
        mappings: [mapping],
      },
      global: {
        stubs: {
          Icon: true,
          UIcon: true,
          Select: {
            props: {
              id: String,
              modelValue: [String, Number, Boolean],
              options: Array,
              searchable: [Boolean, String],
              creatable: Boolean,
              creatablePrefix: String,
            },
            emits: ["update:modelValue"],
            template:
              '<input :id="id" :data-creatable="String(Boolean(creatable))" :data-searchable="String(Boolean(searchable))" :value="modelValue ?? \'\'" @input="$emit(\'update:modelValue\', $event.target.value)" />',
          },
        },
      },
    });

    await wrapper
      .get('[data-hint-trigger][aria-label="admin.groups.form.reasoningEffortMappings"]')
      .trigger("click");
    await flushPromises();
    expect(document.body.querySelector('[role="tooltip"]')?.textContent ?? wrapper.text()).toContain(
      "admin.groups.form.reasoningEffortOffToOnHint",
    );

    const fromInput = wrapper.get(
      `#edit-group-reasoning-${mapping.pairs[0].id}-from`,
    );
    expect(fromInput.attributes("data-creatable")).toBe("true");
    expect(fromInput.attributes("data-searchable")).toBe("true");

    await fromInput.setValue(" UNKNOWN ");
    const emitted = wrapper.emitted("update:mappings");
    expect(emitted).toHaveLength(1);
    expect(emitted?.[0]?.[0]).toEqual([
      expect.objectContaining({
        pairs: [expect.objectContaining({ from: "*", to: "remove" })],
      }),
    ]);

    await fromInput.setValue(" CUSTOM_V2 ");
    expect(wrapper.emitted("update:mappings")?.[1]?.[0]).toEqual([
      expect.objectContaining({
        pairs: [expect.objectContaining({ from: "custom_v2", to: "remove" })],
      }),
    ]);
  });

  it("renders model scope fields for each mapping", () => {
    const mapping = createReasoningEffortMappingRow({
      from: "max",
      to: "low",
      match_type: "prefix",
      model: "gpt",
    });
    const wrapper = mount(ReasoningEffortPolicyFields, {
      props: {
        idPrefix: "create-group-reasoning",
        platform: "openai",
        maxEffort: "",
        overLimit: "downgrade",
        mappings: [mapping],
      },
      global: {
        stubs: {
          Icon: { props: ["name"], template: '<i :data-icon="name" />' },
          Select: {
            props: ["id", "modelValue", "placeholder"],
            template:
              '<input :id="id" :value="modelValue ?? \'\'" :placeholder="placeholder" />',
          },
        },
      },
    });

    expect(wrapper.text()).toContain("admin.groups.form.reasoningEffortMatchType");
    expect(wrapper.text()).toContain("admin.groups.form.reasoningEffortModel");
    expect(wrapper.text()).toContain("admin.groups.form.reasoningEffortFrom");
    expect(wrapper.text()).toContain("admin.groups.form.reasoningEffortTo");
    expect(wrapper.text()).toContain("admin.groups.form.addReasoningEffortPair");

    const modelInput = wrapper.get(
      `#create-group-reasoning-${mapping.id}-model`,
    );
    expect(modelInput.element).toMatchObject({
      value: "gpt",
      placeholder: "admin.groups.form.reasoningEffortModelPlaceholder",
    });
  });

  it("emits a new mapping group with one empty pair", async () => {
    const wrapper = mount(ReasoningEffortPolicyFields, {
      props: {
        idPrefix: "edit-group-reasoning",
        platform: "openai",
        maxEffort: "",
        overLimit: "downgrade",
        mappings: [],
      },
      global: {
        stubs: {
          Icon: { props: ["name"], template: '<i :data-icon="name" />' },
          Select: { template: "<div />" },
        },
      },
    });

    const addBtn = wrapper
      .findAll("button")
      .find((b) => b.text().includes("admin.groups.form.addReasoningEffortMapping"));
    expect(addBtn).toBeDefined();
    await addBtn!.trigger("click");

    const emitted = wrapper.emitted("update:mappings");
    expect(emitted).toHaveLength(1);
    expect(emitted?.[0]?.[0]).toEqual([
      expect.objectContaining({
        match_type: "",
        model: "",
        pairs: [
          expect.objectContaining({
            from: "",
            to: "",
          }),
        ],
      }),
    ]);
  });
});
