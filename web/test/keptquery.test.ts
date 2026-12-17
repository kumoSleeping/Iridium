// The queries kept in this browser (src/data.ts keptQuery): in the device's database, not
// localStorage (the macOS WebKit never checkpoints a localStorage WAL while the app is open).
import { afterEach, expect, test } from "vitest";
import { keepQuery, keptQuery, loadQueries, setQueryShelf } from "../src/data";

// The device's database, in memory: its rows, and each write.
let rows = new Map<string, string>();
let puts: string[] = [];
const shelf = () => {
  rows = new Map();
  puts = [];
  return { all: async () => [...rows], put: async (name: string, raw: string) => void (puts.push(name), rows.set(name, raw)) };
};
setQueryShelf(shelf());
afterEach(() => (setQueryShelf(shelf()), localStorage.clear()));

test("an answer kept in the database, a row of its own, written again only when it changed", () => {
  keepQuery("usage:7:", { n: 1 });
  keepQuery("usage:7:", { n: 1 });
  keepQuery("home", { up: true });
  expect(puts).toEqual(["usage:7:", "home"]);
  keepQuery("usage:7:", { n: 2 });
  expect(puts).toEqual(["usage:7:", "home", "usage:7:"]);
  expect(JSON.parse(rows.get("usage:7:")!)).toEqual({ n: 2 });
  expect(Object.keys(localStorage)).toEqual([]);
});

test("read before the first frame: drawn from at once; an older build's copies moved in and let go", async () => {
  rows.set("apps", JSON.stringify({ apps: [1] }));
  localStorage.setItem("ir:q1:noderows", JSON.stringify({ channels: [] }));
  localStorage.setItem("ir:q1:apps", JSON.stringify({ apps: ["old"] }));
  localStorage.setItem("ir:me7", "{}");
  await loadQueries();
  expect(keptQuery("apps", async () => 0).initialData()).toEqual({ apps: [1] });
  expect(keptQuery("noderows", async () => 0).initialData()).toEqual({ channels: [] });
  expect(rows.get("noderows")).toBe(JSON.stringify({ channels: [] }));
  expect(Object.keys(localStorage)).toEqual(["ir:me7"]);
});

test("an answer kept while the database was read is not put back over", async () => {
  rows.set("home", JSON.stringify({ old: true }));
  const reading = loadQueries();
  keepQuery("home", { fresh: true });
  await reading;
  expect(keptQuery("home", async () => 0).initialData()).toEqual({ fresh: true });
});
