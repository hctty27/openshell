import { memo, useEffect, useMemo, useRef, useState, type ReactNode } from "react";
import { Check, Copy, Play } from "lucide-react";
import { useTranslation } from "react-i18next";
import { t } from "../i18n";
import { highlightCode, isRunnableShellLanguage, normalizeCodeLanguage } from "../features/ai/syntaxHighlight";

interface Props {
  content: string;
  streaming?: boolean;
  onRunCommand?(command: string): void;
}

type BlockNode =
  | { kind: "code"; language: string; code: string }
  | { kind: "heading"; level: 1 | 2 | 3 | 4 | 5 | 6; text: string }
  | { kind: "hr" }
  | { kind: "blockquote"; blocks: BlockNode[] }
  | { kind: "table"; headers: string[]; rows: string[][] }
  | { kind: "list"; ordered: boolean; items: string[] }
  | { kind: "paragraph"; lines: string[] };

const FENCE_OPEN_RE = /^\s{0,3}(`{3,}|~{3,})(.*)$/;
const HEADING_RE = /^\s{0,3}(#{1,6})\s+(.*)$/;
const HR_RE = /^\s{0,3}([-*_])(?:\s*\1){2,}\s*$/;
const BLOCKQUOTE_RE = /^\s{0,3}>\s?(.*)$/;
const TABLE_SEP_RE = /^\s*\|?\s*:?-{3,}:?\s*(?:\|\s*:?-{3,}:?\s*)*\|?\s*$/;
const UL_ITEM_RE = /^\s{0,3}[-*+]\s+(.*)$/;
const OL_ITEM_RE = /^\s{0,3}\d+\.\s+(.*)$/;

function isTableSeparator(line: string): boolean {
  return line.includes("|") && TABLE_SEP_RE.test(line);
}

function parseTableRow(line: string): string[] {
  let trimmed = line.trim();
  if (trimmed.startsWith("|")) trimmed = trimmed.slice(1);
  if (trimmed.endsWith("|") && !trimmed.endsWith("\\|")) trimmed = trimmed.slice(0, -1);
  const cells: string[] = [];
  let current = "";
  for (let i = 0; i < trimmed.length; i++) {
    if (trimmed[i] === "\\" && trimmed[i + 1] === "|") {
      current += "|";
      i++;
      continue;
    }
    if (trimmed[i] === "|") {
      cells.push(current.trim());
      current = "";
      continue;
    }
    current += trimmed[i];
  }
  cells.push(current.trim());
  return cells;
}

function isBlockStart(lines: string[], index: number): boolean {
  const line = lines[index];
  if (!line.trim()) return true;
  if (FENCE_OPEN_RE.test(line)) {
    const m = FENCE_OPEN_RE.exec(line)!;
    if (m[1][0] !== "`" || !m[2].includes("`")) return true;
  }
  if (HEADING_RE.test(line)) return true;
  if (HR_RE.test(line)) return true;
  if (BLOCKQUOTE_RE.test(line)) return true;
  if (UL_ITEM_RE.test(line) || OL_ITEM_RE.test(line)) return true;
  if (line.includes("|") && index + 1 < lines.length && isTableSeparator(lines[index + 1])) return true;
  return false;
}

function parseBlocks(markdown: string): BlockNode[] {
  const normalized = markdown.replace(/\r\n/g, "\n");
  const lines = normalized.split("\n");
  const blocks: BlockNode[] = [];
  let i = 0;

  while (i < lines.length) {
    const line = lines[i];
    if (!line.trim()) {
      i++;
      continue;
    }

    const fenceMatch = FENCE_OPEN_RE.exec(line);
    if (fenceMatch && (fenceMatch[1][0] !== "`" || !fenceMatch[2].includes("`"))) {
      const fenceChar = fenceMatch[1][0];
      const fenceLen = fenceMatch[1].length;
      const language = fenceMatch[2].trim();
      const closeRe = new RegExp(`^\\s{0,3}${fenceChar}{${fenceLen},}\\s*$`);
      const codeLines: string[] = [];
      i++;
      while (i < lines.length) {
        if (closeRe.test(lines[i])) {
          i++;
          break;
        }
        codeLines.push(lines[i]);
        i++;
      }
      blocks.push({ kind: "code", language, code: codeLines.join("\n") });
      continue;
    }

    const headingMatch = HEADING_RE.exec(line);
    if (headingMatch) {
      const level = headingMatch[1].length as 1 | 2 | 3 | 4 | 5 | 6;
      const text = headingMatch[2].replace(/\s+#+\s*$/, "").trim();
      blocks.push({ kind: "heading", level, text });
      i++;
      continue;
    }

    if (HR_RE.test(line)) {
      blocks.push({ kind: "hr" });
      i++;
      continue;
    }

    if (BLOCKQUOTE_RE.test(line)) {
      const quoteLines: string[] = [];
      while (i < lines.length) {
        const bq = BLOCKQUOTE_RE.exec(lines[i]);
        if (!bq) break;
        quoteLines.push(bq[1]);
        i++;
      }
      blocks.push({ kind: "blockquote", blocks: parseBlocks(quoteLines.join("\n")) });
      continue;
    }

    if (line.includes("|") && i + 1 < lines.length && isTableSeparator(lines[i + 1])) {
      const headers = parseTableRow(line);
      const rows: string[][] = [];
      i += 2;
      while (i < lines.length) {
        const rowLine = lines[i];
        if (!rowLine.trim() || !rowLine.includes("|")) break;
        const mFence = FENCE_OPEN_RE.exec(rowLine);
        if (mFence && (mFence[1][0] !== "`" || !mFence[2].includes("`"))) break;
        if (HEADING_RE.test(rowLine) || HR_RE.test(rowLine) || BLOCKQUOTE_RE.test(rowLine)) break;
        const cells = parseTableRow(rowLine);
        while (cells.length < headers.length) cells.push("");
        rows.push(cells.slice(0, headers.length));
        i++;
      }
      blocks.push({ kind: "table", headers, rows });
      continue;
    }

    const ulMatch = UL_ITEM_RE.exec(line);
    if (ulMatch) {
      const items: string[] = [];
      while (i < lines.length) {
        const m = UL_ITEM_RE.exec(lines[i]);
        if (!m) break;
        items.push(m[1].trim());
        i++;
      }
      blocks.push({ kind: "list", ordered: false, items });
      continue;
    }

    const olMatch = OL_ITEM_RE.exec(line);
    if (olMatch) {
      const items: string[] = [];
      while (i < lines.length) {
        const m = OL_ITEM_RE.exec(lines[i]);
        if (!m) break;
        items.push(m[1].trim());
        i++;
      }
      blocks.push({ kind: "list", ordered: true, items });
      continue;
    }

    const paraLines: string[] = [line];
    i++;
    while (i < lines.length && !isBlockStart(lines, i)) {
      paraLines.push(lines[i]);
      i++;
    }
    blocks.push({ kind: "paragraph", lines: paraLines });
  }

  return blocks;
}

function findInlineCodeClose(text: string, afterOpen: number, tickLen: number): number {
  let i = afterOpen;
  while (i < text.length) {
    if (text[i] === "`") {
      let run = 0;
      while (i + run < text.length && text[i + run] === "`") run++;
      if (run === tickLen) return i + run;
      i += run;
      continue;
    }
    i++;
  }
  return -1;
}

function findDelimitedEnd(text: string, openEnd: number, delim: string, wordBoundary = false): number {
  let i = openEnd;
  while (i <= text.length - delim.length) {
    if (text[i] === "`") {
      let tickLen = 0;
      while (i + tickLen < text.length && text[i + tickLen] === "`") tickLen++;
      const closePos = findInlineCodeClose(text, i + tickLen, tickLen);
      i = closePos !== -1 ? closePos : i + tickLen;
      continue;
    }
    if (text.startsWith(delim, i)) {
      const inner = text.slice(openEnd, i);
      if (inner.length > 0 && !/^\s/.test(inner) && !/\s$/.test(inner)) {
        if (delim === "*" && text.startsWith("**", i)) {
          i += 2;
          continue;
        }
        if (delim === "_" && text.startsWith("__", i)) {
          i += 2;
          continue;
        }
        if (wordBoundary) {
          const afterPos = i + delim.length;
          if (afterPos < text.length && /[A-Za-z0-9_]/.test(text[afterPos])) {
            i++;
            continue;
          }
        }
        return i;
      }
    }
    i++;
  }
  return -1;
}

function safeLinkUrl(raw: string): string | null {
  let trimmed = raw.trim();
  if (trimmed.startsWith("<") && trimmed.endsWith(">")) {
    trimmed = trimmed.slice(1, -1).trim();
  }
  if (!trimmed || /[\x00-\x1f\s]/.test(trimmed)) return null;
  if (/^(?:https?:\/\/|mailto:)/i.test(trimmed)) return trimmed;
  return null;
}

function parseLinkAt(text: string, start: number): { label: string; url: string; end: number } | null {
  if (text[start] !== "[") return null;
  let i = start + 1;
  let depth = 1;
  while (i < text.length && depth > 0) {
    if (text[i] === "\\" && i + 1 < text.length) {
      i += 2;
      continue;
    }
    if (text[i] === "`") {
      let tickLen = 0;
      while (i + tickLen < text.length && text[i + tickLen] === "`") tickLen++;
      const closePos = findInlineCodeClose(text, i + tickLen, tickLen);
      i = closePos !== -1 ? closePos : i + tickLen;
      continue;
    }
    if (text[i] === "[") depth++;
    else if (text[i] === "]") depth--;
    if (depth === 0) break;
    i++;
  }
  if (depth !== 0 || text[i + 1] !== "(") return null;
  const label = text.slice(start + 1, i);
  let j = i + 2;
  let parenDepth = 1;
  while (j < text.length && parenDepth > 0) {
    if (text[j] === "\\" && j + 1 < text.length) {
      j += 2;
      continue;
    }
    if (text[j] === "(") parenDepth++;
    else if (text[j] === ")") parenDepth--;
    if (parenDepth === 0) break;
    j++;
  }
  if (parenDepth !== 0) return null;
  return { label, url: text.slice(i + 2, j), end: j + 1 };
}

function parseInline(text: string, keyPrefix: string, depth = 0): ReactNode[] {
  if (!text) return [];
  if (depth > 8) return [text];

  const nodes: ReactNode[] = [];
  let plain = "";
  let keyCounter = 0;
  const flushPlain = () => {
    if (plain) {
      nodes.push(plain);
      plain = "";
    }
  };

  let pos = 0;
  while (pos < text.length) {
    const ch = text[pos];

    if (ch === "\\" && pos + 1 < text.length && /[`*_~[\]()\\]/.test(text[pos + 1])) {
      plain += text[pos + 1];
      pos += 2;
      continue;
    }

    if (ch === "`") {
      let tickLen = 0;
      while (pos + tickLen < text.length && text[pos + tickLen] === "`") tickLen++;
      const closePos = findInlineCodeClose(text, pos + tickLen, tickLen);
      if (closePos !== -1) {
        flushPlain();
        const codeText = text.slice(pos + tickLen, closePos - tickLen);
        nodes.push(<code key={`${keyPrefix}-c${keyCounter++}`}>{codeText}</code>);
        pos = closePos;
        continue;
      }
      plain += text.slice(pos, pos + tickLen);
      pos += tickLen;
      continue;
    }

    if (ch === "[") {
      const link = parseLinkAt(text, pos);
      if (link) {
        const href = safeLinkUrl(link.url);
        if (href) {
          flushPlain();
          const id = `${keyPrefix}-a${keyCounter++}`;
          nodes.push(
            <a key={id} href={href} target="_blank" rel="noopener noreferrer">
              {parseInline(link.label, id, depth + 1)}
            </a>,
          );
          pos = link.end;
          continue;
        }
        flushPlain();
        const id = `${keyPrefix}-u${keyCounter++}`;
        nodes.push("[", ...parseInline(link.label, id, depth + 1), `](${link.url})`);
        pos = link.end;
        continue;
      }
    }

    if (text.startsWith("**", pos) && !text.startsWith("***", pos)) {
      const closeIdx = findDelimitedEnd(text, pos + 2, "**");
      if (closeIdx !== -1) {
        flushPlain();
        const id = `${keyPrefix}-b${keyCounter++}`;
        nodes.push(<strong key={id}>{parseInline(text.slice(pos + 2, closeIdx), id, depth + 1)}</strong>);
        pos = closeIdx + 2;
        continue;
      }
    }

    if (text.startsWith("~~", pos)) {
      const closeIdx = findDelimitedEnd(text, pos + 2, "~~");
      if (closeIdx !== -1) {
        flushPlain();
        const id = `${keyPrefix}-d${keyCounter++}`;
        nodes.push(<del key={id}>{parseInline(text.slice(pos + 2, closeIdx), id, depth + 1)}</del>);
        pos = closeIdx + 2;
        continue;
      }
    }

    if (ch === "*" && !text.startsWith("**", pos)) {
      const closeIdx = findDelimitedEnd(text, pos + 1, "*");
      if (closeIdx !== -1) {
        flushPlain();
        const id = `${keyPrefix}-i${keyCounter++}`;
        nodes.push(<em key={id}>{parseInline(text.slice(pos + 1, closeIdx), id, depth + 1)}</em>);
        pos = closeIdx + 1;
        continue;
      }
    }

    if (ch === "_" && !text.startsWith("__", pos) && (pos === 0 || !/[A-Za-z0-9_]/.test(text[pos - 1]))) {
      const closeIdx = findDelimitedEnd(text, pos + 1, "_", true);
      if (closeIdx !== -1) {
        flushPlain();
        const id = `${keyPrefix}-u${keyCounter++}`;
        nodes.push(<em key={id}>{parseInline(text.slice(pos + 1, closeIdx), id, depth + 1)}</em>);
        pos = closeIdx + 1;
        continue;
      }
    }

    plain += ch;
    pos++;
  }

  flushPlain();
  return nodes;
}

const AICodeBlock = memo(function AICodeBlock({
  language,
  code,
  streaming,
  onRunCommand,
}: {
  language: string;
  code: string;
  streaming: boolean;
  onRunCommand?(command: string): void;
}) {
  useTranslation("ai");
  const [copied, setCopied] = useState(false);
  const timerRef = useRef<ReturnType<typeof setTimeout> | null>(null);

  useEffect(() => () => {
    if (timerRef.current !== null) clearTimeout(timerRef.current);
  }, []);

  const normalizedLang = normalizeCodeLanguage(language);
  const tokens = useMemo(() => highlightCode(code, language), [code, language]);
  const canRun = Boolean(onRunCommand) && !streaming && isRunnableShellLanguage(language) && code.trim().length > 0;

  const handleCopy = () => {
    try {
      const write = navigator.clipboard?.writeText(code);
      void Promise.resolve(write).catch(() => {});
    } catch {
      // Ignore clipboard failures in restricted environments.
    }
    setCopied(true);
    if (timerRef.current !== null) clearTimeout(timerRef.current);
    timerRef.current = setTimeout(() => {
      timerRef.current = null;
      setCopied(false);
    }, 1500);
  };

  const handleRun = () => {
    if (!onRunCommand) return;
    let cmd = code.trim();
    if (normalizedLang === "console") {
      cmd = cmd
        .split("\n")
        .map(line => (line.startsWith("$ ") ? line.slice(2) : line))
        .join("\n")
        .trim();
    }
    if (cmd) onRunCommand(cmd);
  };

  const copyLabel = t(copied ? "ai:copiedCode" : "ai:copyCode");

  return (
    <div className="ai-code-block">
      <div className="ai-code-header">
        <span className="ai-code-lang">{normalizedLang || "code"}</span>
        <div className="ai-code-actions">
          <button type="button" className="ai-code-btn" aria-label={copyLabel} title={copyLabel} onClick={handleCopy}>
            {copied ? <Check size={12} aria-hidden="true" /> : <Copy size={12} aria-hidden="true" />}
            <span>{copyLabel}</span>
          </button>
          {canRun && (
            <button type="button" className="ai-code-btn" aria-label={t("ai:runInTerminal")}
              title={t("ai:runInTerminalTitle")} onClick={handleRun}>
              <Play size={12} aria-hidden="true" />
              <span>{t("ai:runInTerminal")}</span>
            </button>
          )}
        </div>
      </div>
      <pre className="ai-code-pre"><code>{tokens.map((tok, index) => (
        tok.type === "plain"
          ? tok.text
          : <span key={index} className={`ai-tok-${tok.type}`}>{tok.text}</span>
      ))}</code></pre>
    </div>
  );
});

function renderHeading(level: 1 | 2 | 3 | 4 | 5 | 6, key: string, children: ReactNode) {
  switch (level) {
    case 1: return <h1 key={key}>{children}</h1>;
    case 2: return <h2 key={key}>{children}</h2>;
    case 3: return <h3 key={key}>{children}</h3>;
    case 4: return <h4 key={key}>{children}</h4>;
    case 5: return <h5 key={key}>{children}</h5>;
    case 6: return <h6 key={key}>{children}</h6>;
  }
}

function renderBlocks(
  blocks: BlockNode[],
  prefix: string,
  streaming: boolean,
  onRunCommand?: (command: string) => void,
): ReactNode[] {
  return blocks.map((block, index) => {
    const key = `${prefix}-${index}`;
    switch (block.kind) {
      case "code":
        return (
          <AICodeBlock
            key={key}
            language={block.language}
            code={block.code}
            streaming={streaming}
            onRunCommand={onRunCommand}
          />
        );
      case "heading":
        return renderHeading(block.level, key, parseInline(block.text, key));
      case "hr":
        return <hr key={key} />;
      case "blockquote":
        return <blockquote key={key}>{renderBlocks(block.blocks, key, streaming, onRunCommand)}</blockquote>;
      case "table":
        return (
          <div key={key} className="ai-md-table-wrap">
            <table>
              <thead>
                <tr>
                  {block.headers.map((header, ci) => (
                    <th key={`${key}-h${ci}`}>{parseInline(header, `${key}-h${ci}`)}</th>
                  ))}
                </tr>
              </thead>
              <tbody>
                {block.rows.map((row, ri) => (
                  <tr key={`${key}-r${ri}`}>
                    {row.map((cell, ci) => (
                      <td key={`${key}-r${ri}c${ci}`}>{parseInline(cell, `${key}-r${ri}c${ci}`)}</td>
                    ))}
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        );
      case "list": {
        const items = block.items.map((item, li) => (
          <li key={`${key}-li${li}`}>{parseInline(item, `${key}-li${li}`)}</li>
        ));
        return block.ordered ? <ol key={key}>{items}</ol> : <ul key={key}>{items}</ul>;
      }
      case "paragraph":
        return (
          <p key={key}>
            {block.lines.map((line, li) => (
              <span key={`${key}-l${li}`}>
                {li > 0 && <br />}
                {parseInline(line, `${key}-l${li}`)}
              </span>
            ))}
          </p>
        );
    }
  });
}

export default memo(function AIMarkdown({ content, streaming = false, onRunCommand }: Props) {
  const blocks = useMemo(() => parseBlocks(content), [content]);
  return <div className="ai-markdown">{renderBlocks(blocks, "md", streaming, onRunCommand)}</div>;
});
