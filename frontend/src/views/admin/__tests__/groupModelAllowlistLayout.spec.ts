import { readFileSync } from "node:fs";
import { fileURLToPath } from "node:url";
import { dirname, resolve } from "node:path";

import { describe, expect, it } from "vitest";

const currentDir = dirname(fileURLToPath(import.meta.url));
const groupFormDialogSource = readFileSync(
  resolve(currentDir, "../../../components/admin/groups/GroupFormDialog.vue"),
  "utf8",
);

describe("groups model allowlist layout", () => {
  it("keeps the toolbar outside of the scrolling list content", () => {
    expect(groupFormDialogSource).toContain("overflow-hidden rounded-lg border");
    expect(groupFormDialogSource).toContain("max-h-64 space-y-2 overflow-y-auto p-2");
    expect(groupFormDialogSource).not.toContain("sticky top-0");
  });

  it("uses a wide dialog and keeps model pricing controls responsive", () => {
    expect(groupFormDialogSource).toContain('width="wide"');
    expect(groupFormDialogSource).toContain(
      'class="shrink-0 whitespace-nowrap"',
    );
  });
});
