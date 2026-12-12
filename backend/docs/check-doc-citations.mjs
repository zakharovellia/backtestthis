// Verifies file:line citations in the streamer contract doc and exact snippets
// for the claims file. Fails loudly on a missing file, out-of-range line, or
// snippet that is not on the cited lines.
import { readFileSync, existsSync } from "node:fs";
import { resolve } from "node:path";

const root = resolve(import.meta.dirname, "../..");
const docPath = resolve(root, "backend/docs/streamer-contract.md");
const claimsPath = resolve(import.meta.dirname, "streamer-contract.claims.jsonl");

const doc = readFileSync(docPath, "utf8");
const citationRe = /(streamer\/[\w./-]+\.(?:go|mod)):(\d+)(?:-(\d+))?/g;

const lineCache = new Map();
function lines(file) {
  if (!lineCache.has(file)) {
    const path = resolve(root, file);
    if (!existsSync(path)) throw new Error(`missing file ${file}`);
    lineCache.set(file, readFileSync(path, "utf8").split("\n"));
  }
  return lineCache.get(file);
}

function citedText(file, from, to) {
  const all = lines(file);
  if (from < 1 || to > all.length) {
    throw new Error(`${file}:${from}-${to} outside 1..${all.length}`);
  }
  return all.slice(from - 1, to).join("\n");
}

const citations = new Set();
for (const match of doc.matchAll(citationRe)) {
  const [, file, rawFrom, rawTo] = match;
  const from = Number(rawFrom);
  const to = rawTo ? Number(rawTo) : from;
  citations.add(`${file}:${from}${rawTo ? `-${to}` : ""}`);
}

const failures = [];
for (const citation of citations) {
  const [file, range] = citation.split(/:(?=\d)/);
  const [from, to = from] = range.split("-").map(Number);
  try {
    const text = citedText(file, from, to);
    if (text.trim() === "") failures.push(`${citation}: empty lines`);
  } catch (error) {
    failures.push(`${citation}: ${error.message}`);
  }
}

const claims = readFileSync(claimsPath, "utf8")
  .split("\n")
  .filter((line) => line.trim() !== "")
  .map((line) => JSON.parse(line));

for (const claim of claims) {
  const [file, range] = claim.citation.split(/:(?=\d)/);
  const [from, to = from] = range.split("-").map(Number);
  try {
    const text = citedText(file, from, to);
    if (!text.includes(claim.contains)) {
      failures.push(`${claim.id} (${claim.citation}): missing ${JSON.stringify(claim.contains)}`);
    }
  } catch (error) {
    failures.push(`${claim.id} (${claim.citation}): ${error.message}`);
  }
}

console.log(`citations: ${citations.size}`);
console.log(`claims: ${claims.length}`);
if (failures.length > 0) {
  console.error(failures.join("\n"));
  process.exit(1);
}
console.log("all citations and claims verified");
