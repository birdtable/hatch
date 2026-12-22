// Prints "<line> <class>" for each hit the shared check.mjs finds in the file named by argv[3], one per hit,
// in its own order. argv[2] is the folder of the shared public-text check. The Go test holds this output to
// the Go scanner's over the same file.
import { readFileSync } from "node:fs";
import { join } from "node:path";
import { pathToFileURL } from "node:url";

const dir = process.argv[2];
const { load, scan } = await import(pathToFileURL(join(dir, "check.mjs")).href);
const classes = load(readFileSync(join(dir, "patterns.json"), "utf8"));
const text = readFileSync(process.argv[3], "utf8");
// The same text twice: as text, and as the lines of a binary file.
for (const binary of [false, true])
  for (const h of scan(classes, text, binary)) console.log(`${binary ? "binary " : ""}${h.line} ${h.cls.name}`);
