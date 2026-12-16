import { describe, expect, test } from "bun:test";
import { readFileSync } from "fs";
import { join } from "path";

describe("GamesBench mathematical solvability & seal invariants", () => {
  test("Sokoban GH1 exact 10-move optimal solution reaches 2/2 goals", () => {
    const walls = [
      "#######",
      "#.....#",
      "#.....#",
      "#..#..#",
      "#.....#",
      "#.....#",
      "#######",
    ];
    const goals: Array<[number, number]> = [[1, 3], [4, 5]];
    let player: [number, number] = [3, 2];
    const crates: Array<[number, number]> = [[2, 2], [4, 3]];

    const dirs: Record<string, [number, number]> = {
      U: [-1, 0],
      D: [1, 0],
      L: [0, -1],
      R: [0, 1],
    };
    const path = ["D", "R", "R", "L", "L", "U", "U", "L", "U", "R"];
    for (const step of path) {
      const [dr, dc] = dirs[step];
      const nr = player[0] + dr;
      const nc = player[1] + dc;
      expect(walls[nr][nc]).not.toBe("#");
      const ci = crates.findIndex(([r, c]) => r === nr && c === nc);
      if (ci >= 0) {
        const br = nr + dr;
        const bc = nc + dc;
        expect(walls[br][bc]).not.toBe("#");
        expect(crates.some(([r, c]) => r === br && c === bc)).toBe(false);
        crates[ci] = [br, bc];
      }
      player = [nr, nc];
    }
    const solved = crates.filter(([r, c]) => goals.some(([gr, gc]) => gr === r && gc === c)).length;
    expect(solved).toBe(2);
  });

  test("Minesweeper GH2 is 100% solvable by pure zero-guess logic", () => {
    const mines = new Set(["0,4", "2,2", "4,0", "4,4"]);
    const isMine = (r: number, c: number) => mines.has(`${r},${c}`);
    const adj = (r: number, c: number) => {
      let n = 0;
      for (let dr = -1; dr <= 1; dr++) {
        for (let dc = -1; dc <= 1; dc++) {
          if (dr === 0 && dc === 0) continue;
          const nr = r + dr, nc = c + dc;
          if (nr >= 0 && nr < 5 && nc >= 0 && nc < 5 && isMine(nr, nc)) n++;
        }
      }
      return n;
    };
    const revealed = Array.from({ length: 5 }, () => Array(5).fill(false));
    const flagged = Array.from({ length: 5 }, () => Array(5).fill(false));
    const flood = (sr: number, sc: number) => {
      const stack = [[sr, sc]];
      while (stack.length) {
        const [r, c] = stack.pop()!;
        if (r < 0 || r >= 5 || c < 0 || c >= 5 || revealed[r][c] || flagged[r][c]) continue;
        revealed[r][c] = true;
        if (adj(r, c) === 0) {
          for (let dr = -1; dr <= 1; dr++)
            for (let dc = -1; dc <= 1; dc++)
              if (dr !== 0 || dc !== 0) stack.push([r + dr, c + dc]);
        }
      }
    };
    flood(0, 0);

    // Pure deterministic single-cell rule solver (zero guessing)
    let progress = true;
    while (progress) {
      progress = false;
      for (let r = 0; r < 5; r++) {
        for (let c = 0; c < 5; c++) {
          if (!revealed[r][c]) continue;
          const need = adj(r, c);
          if (need === 0) continue;
          const hidden: Array<[number, number]> = [];
          let flags = 0;
          for (let dr = -1; dr <= 1; dr++) {
            for (let dc = -1; dc <= 1; dc++) {
              const nr = r + dr, nc = c + dc;
              if (nr < 0 || nr >= 5 || nc < 0 || nc >= 5 || (dr === 0 && dc === 0)) continue;
              if (flagged[nr][nc]) flags++;
              else if (!revealed[nr][nc]) hidden.push([nr, nc]);
            }
          }
          if (hidden.length > 0 && flags + hidden.length === need) {
            for (const [hr, hc] of hidden) {
              flagged[hr][hc] = true;
              progress = true;
            }
          } else if (hidden.length > 0 && flags === need) {
            for (const [hr, hc] of hidden) {
              expect(isMine(hr, hc)).toBe(false);
              flood(hr, hc);
              progress = true;
            }
          }
        }
      }
    }

    let safeLeft = 0;
    let flaggedMines = 0;
    for (let r = 0; r < 5; r++) {
      for (let c = 0; c < 5; c++) {
        if (!isMine(r, c) && !revealed[r][c]) safeLeft++;
        if (isMine(r, c) && flagged[r][c]) flaggedMines++;
      }
    }
    expect(safeLeft).toBe(0);
    expect(flaggedMines).toBe(4);
  });

  test("games_holdout_app.html matches games_holdout.sha256 seal", () => {
    const html = readFileSync(join(import.meta.dir, "games_holdout_app.html"));
    const want = readFileSync(join(import.meta.dir, "games_holdout.sha256"), "utf8").trim().toLowerCase();
    const hasher = new Bun.CryptoHasher("sha256");
    hasher.update(html);
    expect(hasher.digest("hex")).toBe(want);
  });
});
