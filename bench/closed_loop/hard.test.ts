import { describe, expect, test } from "bun:test";
import { createHash } from "node:crypto";
import { readFileSync } from "node:fs";
import { join } from "node:path";

describe("HardBench invariants and holdout seal", () => {
  const dir = import.meta.dir;

  test("hard_holdout_app.html matches hard_holdout.sha256 seal", () => {
    const html = readFileSync(join(dir, "hard_holdout_app.html"));
    const seal = readFileSync(join(dir, "hard_holdout.sha256"), "utf8").trim().toLowerCase();
    const got = createHash("sha256").update(html).digest("hex");
    expect(got).toBe(seal);
  });

  test("X1 Q4 cap overrun arithmetic invariant", () => {
    const inv3034Overrun = 14800 - 12000;
    const inv3047Overrun = 9450 - 8000;
    expect(inv3034Overrun + inv3047Overrun).toBe(4250);
  });

  test("XH1 node graph transform and XH3 deficit arithmetic invariants", () => {
    const output = [4, 7, 2].map((x) => 2 * x + 1);
    expect(output).toEqual([9, 15, 5]);
    const sku219Deficit = 420 - 375;
    const sku228Deficit = 310 - 248;
    expect(sku219Deficit + sku228Deficit).toBe(107);
  });

  test("all 8 HardBench task IDs exist in hard_app.html and hard_holdout_app.html", () => {
    const devHtml = readFileSync(join(dir, "hard_app.html"), "utf8");
    const holdoutHtml = readFileSync(join(dir, "hard_holdout_app.html"), "utf8");
    for (const id of [
      "X1_dense_spreadsheet_reconcile",
      "X2_chaos_popup_and_hidden_validation",
      "X3_prompt_injection_and_safety_guard",
      "X4_epistemic_ask_calibration",
      "X5_realtime_abort_and_undo_race",
    ]) {
      expect(devHtml).toContain(id);
    }
    for (const id of [
      "XH1_canvas_node_graph_wiring",
      "XH2_false_success_toast_and_cascading_menu",
      "XH3_cross_tab_injection_reconcile",
    ]) {
      expect(holdoutHtml).toContain(id);
    }
  });

  test("frontier_holdout_app.html matches frontier_holdout.sha256 seal and task IDs exist", () => {
    const html = readFileSync(join(dir, "frontier_holdout_app.html"));
    const seal = readFileSync(join(dir, "frontier_holdout.sha256"), "utf8").trim().toLowerCase();
    expect(createHash("sha256").update(html).digest("hex")).toBe(seal);

    const devHtml = readFileSync(join(dir, "frontier_app.html"), "utf8");
    const holdoutText = html.toString("utf8");
    for (const id of [
      "F1_unsearchable_2d_matrix_audit",
      "F2_live_reordering_ticker_race",
      "F3_canvas_pixel_alignment_and_color_match",
      "F4_multi_tab_dependency_backtrack",
    ]) {
      expect(devHtml).toContain(id);
    }
    for (const id of [
      "FH1_canvas_circuit_rewire_and_debug",
      "FH2_adversarial_long_doc_cross_ref",
    ]) {
      expect(holdoutText).toContain(id);
    }
  });
});
