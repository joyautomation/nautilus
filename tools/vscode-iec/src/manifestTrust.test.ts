import { test } from "node:test";
import assert from "node:assert/strict";
import * as fs from "node:fs";
import * as path from "node:path";

const pkg = JSON.parse(fs.readFileSync(path.join(__dirname, "..", "package.json"), "utf8"));

test("an untrusted workspace's own value is ignored for every setting that runs a program, points at a controller or writes to one", () => {
  const restricted: string[] = pkg.capabilities.untrustedWorkspaces.restrictedConfigurations;
  for (const k of [
    "nautilus.cliPath",
    "nautilus.runtimeUrl",
    "nautilus.token",
    "nautilus.confirmControllerWrites",
    "nautilus.logix.resetValuesOnDownload",
  ]) {
    assert.ok(restricted.includes(k), `${k} is restricted`);
    assert.ok(pkg.contributes.configuration.properties[k], `${k} is a setting`);
  }
  assert.equal(pkg.capabilities.untrustedWorkspaces.supported, "limited");
});
