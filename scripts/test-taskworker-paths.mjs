// Extract only the two functions being tested. This harness supplies a recording
// stub in place of rm. It does not import worker.mjs or any deletion API.
import { readFileSync } from "node:fs";
import path from "node:path";
import { runInNewContext } from "node:vm";
import assert from "node:assert/strict";

const source = readFileSync("taskworker/worker.mjs", "utf8");
const section = (start, end) => {
  const lo = source.indexOf(start);
  const hi = source.indexOf(end, lo);
  assert(lo >= 0 && hi > lo, "unexpected source layout");
  return source.slice(lo, hi);
};
const basePath = "/synthetic/application";
const resolver = section("const resolvePath =", "const ensureParentDir =");
const method = section("RemoveFile: async", "CopyFile: async");
const calls = [];
const simulate = runInNewContext(resolver + "\n({" + method + "}).RemoveFile", {
  state: { basePath },
  path: path.posix,
  rm: async (target, options) => {
    calls.push({ target, recursive: options.recursive });
  },
});
const failures = [];
for (const input of [
  undefined,
  null,
  "",
  "   ",
  ".",
  "./",
  "temp/..",
  "..",
  "/synthetic",
  basePath,
  basePath + "///",
  "/",
]) {
  calls.length = 0;
  let rejected = false;
  try {
    await simulate(input);
  } catch {
    rejected = true;
  }
  if (!rejected || calls.length > 0) failures.push({ input: String(input), calls: [...calls] });
}
calls.length = 0;
assert.equal(await simulate("cache/old.json"), "Success");
assert.deepEqual(calls, [{ target: basePath + "/cache/old.json", recursive: true }]);
assert.equal(failures.length, 0, "Reserved values must be rejected before invoking rm");
