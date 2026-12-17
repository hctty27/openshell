export type HighlightTokenType =
  | "plain"
  | "keyword"
  | "string"
  | "comment"
  | "number"
  | "flag"
  | "var"
  | "key";

export interface HighlightToken {
  type: HighlightTokenType;
  text: string;
}

type LangGroup = "shell" | "json" | "config" | "sql" | "prog" | "unknown";

const RUNNABLE_SHELL_LANGUAGES = new Set(["", "sh", "bash", "zsh", "shell", "fish", "console"]);

const SHELL_KEYWORDS = new Set([
  "if", "then", "else", "elif", "fi", "for", "in", "do", "done", "while", "case", "esac",
  "function", "export", "local", "return", "exit", "sudo", "cd", "echo", "printf", "grep",
  "awk", "sed", "find", "systemctl", "journalctl", "docker", "kubectl", "git", "nginx",
  "curl", "ss", "ps", "df", "free", "chmod", "chown", "tar", "rsync", "ssh", "scp",
]);

const CONFIG_KEYWORDS = new Set(["true", "false", "null", "on", "off", "yes", "no"]);

const SQL_KEYWORDS = new Set([
  "SELECT", "FROM", "WHERE", "JOIN", "LEFT", "RIGHT", "INNER", "OUTER", "ON", "AS",
  "AND", "OR", "NOT", "IN", "IS", "NULL", "GROUP", "ORDER", "BY", "HAVING", "LIMIT",
  "OFFSET", "INSERT", "INTO", "VALUES", "UPDATE", "SET", "DELETE", "CREATE", "ALTER",
  "DROP", "TABLE", "INDEX", "VIEW", "DATABASE", "BEGIN", "COMMIT", "ROLLBACK",
  "EXPLAIN", "ANALYZE", "SHOW", "DESCRIBE", "DISTINCT", "COUNT", "SUM", "AVG",
  "MIN", "MAX", "CASE", "WHEN", "THEN", "ELSE", "END", "UNION", "ALL", "EXISTS",
]);

const PROG_KEYWORDS = new Set([
  "const", "let", "var", "function", "return", "if", "else", "for", "while", "switch",
  "case", "break", "continue", "class", "interface", "type", "import", "export", "from",
  "default", "async", "await", "try", "catch", "finally", "throw", "new", "def", "elif",
  "pass", "with", "yield", "lambda", "func", "package", "struct", "defer", "chan",
  "select", "range", "nil", "true", "false", "None", "True", "False",
  "FROM", "RUN", "COPY", "WORKDIR", "ENV", "EXPOSE", "CMD", "ENTRYPOINT",
]);

export function normalizeCodeLanguage(raw?: string): string {
  if (!raw) return "";
  const trimmed = raw.trim().toLowerCase();
  if (!trimmed) return "";
  const match = /^[^\s{]+/.exec(trimmed);
  return match ? match[0] : "";
}

export function isRunnableShellLanguage(raw?: string): boolean {
  return RUNNABLE_SHELL_LANGUAGES.has(normalizeCodeLanguage(raw));
}

function classifyLang(lang: string): LangGroup {
  switch (lang) {
    case "sh": case "bash": case "zsh": case "shell": case "fish": case "console":
      return "shell";
    case "json": case "jsonc":
      return "json";
    case "yaml": case "yml": case "toml": case "ini": case "conf": case "nginx": case "properties": case "env":
      return "config";
    case "sql": case "postgres": case "postgresql": case "psql": case "mysql": case "mariadb": case "sqlite":
      return "sql";
    case "js": case "javascript": case "ts": case "typescript": case "jsx": case "tsx":
    case "py": case "python": case "go": case "golang": case "rs": case "rust":
    case "java": case "c": case "cpp": case "dockerfile": case "css": case "html": case "xml":
      return "prog";
    default:
      return "unknown";
  }
}

function pushToken(tokens: HighlightToken[], type: HighlightTokenType, text: string): void {
  if (!text) return;
  if (type === "plain" && tokens.length > 0 && tokens[tokens.length - 1].type === "plain") {
    tokens[tokens.length - 1].text += text;
    return;
  }
  tokens.push({ type, text });
}

function isWordBoundaryBefore(code: string, pos: number): boolean {
  return pos === 0 || !/[A-Za-z0-9_]/.test(code[pos - 1]);
}

function isWordBoundaryAfter(code: string, end: number): boolean {
  return end >= code.length || !/[A-Za-z0-9_]/.test(code[end]);
}

function scanQuoted(code: string, start: number, quote: string, allowEscape: boolean): number {
  let i = start + 1;
  while (i < code.length) {
    if (allowEscape && code[i] === "\\" && i + 1 < code.length) {
      i += 2;
      continue;
    }
    if (code[i] === quote) return i + 1;
    if (quote !== "`" && code[i] === "\n") return i;
    i++;
  }
  return code.length;
}

function scanSQLString(code: string, start: number): number {
  let i = start + 1;
  while (i < code.length) {
    if (code[i] === "'" && code[i + 1] === "'") {
      i += 2;
      continue;
    }
    if (code[i] === "'") return i + 1;
    i++;
  }
  return code.length;
}

function scanBlockComment(code: string, start: number): number {
  const end = code.indexOf("*/", start + 2);
  return end === -1 ? code.length : end + 2;
}

function scanToEOL(code: string, start: number): number {
  const nl = code.indexOf("\n", start);
  return nl === -1 ? code.length : nl;
}

function isLineStartOrSpace(code: string, pos: number): boolean {
  return pos === 0 || /\s/.test(code[pos - 1]);
}

export function highlightCode(code: string, rawLanguage?: string): HighlightToken[] {
  if (!code) return [];
  const lang = normalizeCodeLanguage(rawLanguage);
  const group = classifyLang(lang);
  if (code.length > 20000 || group === "unknown") {
    return [{ type: "plain", text: code }];
  }

  const tokens: HighlightToken[] = [];
  let pos = 0;

  while (pos < code.length) {
    const ch = code[pos];

    if (group === "shell") {
      if (ch === "#" && (pos === 0 || /[\s;|&(]/.test(code[pos - 1]))) {
        const end = scanToEOL(code, pos);
        pushToken(tokens, "comment", code.slice(pos, end));
        pos = end;
        continue;
      }
      if (ch === '"' || ch === "'") {
        const end = scanQuoted(code, pos, ch, ch === '"');
        pushToken(tokens, "string", code.slice(pos, end));
        pos = end;
        continue;
      }
      if (ch === "$") {
        const varMatch = /^\$(?:\{[A-Za-z0-9_.:-]+\}|[A-Za-z_][A-Za-z0-9_]*|[0-9@#?*!$])/.exec(code.slice(pos));
        if (varMatch) {
          pushToken(tokens, "var", varMatch[0]);
          pos += varMatch[0].length;
          continue;
        }
      }
      if (ch === "-" && isLineStartOrSpace(code, pos)) {
        const flagMatch = /^--?[A-Za-z0-9][A-Za-z0-9_-]*/.exec(code.slice(pos));
        if (flagMatch) {
          pushToken(tokens, "flag", flagMatch[0]);
          pos += flagMatch[0].length;
          continue;
        }
      }
      if (/[0-9]/.test(ch) && isLineStartOrSpace(code, pos)) {
        const numMatch = /^[0-9]+(?:\.[0-9]+)?(?=$|[\s;|&)])/.exec(code.slice(pos));
        if (numMatch) {
          pushToken(tokens, "number", numMatch[0]);
          pos += numMatch[0].length;
          continue;
        }
      }
      if (/[A-Za-z_]/.test(ch) && isWordBoundaryBefore(code, pos)) {
        const wordMatch = /^[A-Za-z_][A-Za-z0-9_-]*/.exec(code.slice(pos));
        if (wordMatch) {
          const word = wordMatch[0];
          const end = pos + word.length;
          if (SHELL_KEYWORDS.has(word) && isWordBoundaryAfter(code, end) && (end >= code.length || /[\s;|&)]/.test(code[end]))) {
            pushToken(tokens, "keyword", word);
          } else {
            pushToken(tokens, "plain", word);
          }
          pos = end;
          continue;
        }
      }
    } else if (group === "json") {
      if (ch === "/" && code[pos + 1] === "/") {
        const end = scanToEOL(code, pos);
        pushToken(tokens, "comment", code.slice(pos, end));
        pos = end;
        continue;
      }
      if (ch === "/" && code[pos + 1] === "*") {
        const end = scanBlockComment(code, pos);
        pushToken(tokens, "comment", code.slice(pos, end));
        pos = end;
        continue;
      }
      if (ch === '"') {
        const end = scanQuoted(code, pos, '"', true);
        const after = code.slice(end).match(/^\s*:/);
        pushToken(tokens, after ? "key" : "string", code.slice(pos, end));
        pos = end;
        continue;
      }
      if (/[tfn]/.test(ch) && isWordBoundaryBefore(code, pos)) {
        const kwMatch = /^(?:true|false|null)\b/.exec(code.slice(pos));
        if (kwMatch) {
          pushToken(tokens, "keyword", kwMatch[0]);
          pos += kwMatch[0].length;
          continue;
        }
      }
      if ((ch === "-" || /[0-9]/.test(ch)) && (pos === 0 || /[\s,:\[]/.test(code[pos - 1]))) {
        const numMatch = /^-?(?:0|[1-9][0-9]*)(?:\.[0-9]+)?(?:[eE][+-]?[0-9]+)?(?=$|[\s,\}\]])/.exec(code.slice(pos));
        if (numMatch) {
          pushToken(tokens, "number", numMatch[0]);
          pos += numMatch[0].length;
          continue;
        }
      }
    } else if (group === "config") {
      if ((ch === "#" || ch === ";") && (pos === 0 || /\s/.test(code[pos - 1]))) {
        const end = scanToEOL(code, pos);
        pushToken(tokens, "comment", code.slice(pos, end));
        pos = end;
        continue;
      }
      if (ch === '"' || ch === "'") {
        const end = scanQuoted(code, pos, ch, ch === '"');
        pushToken(tokens, "string", code.slice(pos, end));
        pos = end;
        continue;
      }
      if (/[A-Za-z_]/.test(ch)) {
        const linePrefix = code.slice(code.lastIndexOf("\n", pos - 1) + 1, pos);
        if (/^[ \t]*(?:-[ \t]+)?$/.test(linePrefix)) {
          const keyMatch = /^[A-Za-z_][A-Za-z0-9_.-]*(?=\s*(?::(?:\s|$)|=))/.exec(code.slice(pos));
          if (keyMatch) {
            pushToken(tokens, "key", keyMatch[0]);
            pos += keyMatch[0].length;
            continue;
          }
        }
        if (isWordBoundaryBefore(code, pos)) {
          const wordMatch = /^[A-Za-z_][A-Za-z0-9_-]*/.exec(code.slice(pos));
          if (wordMatch) {
            const word = wordMatch[0];
            const end = pos + word.length;
            pushToken(tokens, CONFIG_KEYWORDS.has(word.toLowerCase()) && isWordBoundaryAfter(code, end) ? "keyword" : "plain", word);
            pos = end;
            continue;
          }
        }
      }
      if (/[0-9]/.test(ch) && isLineStartOrSpace(code, pos)) {
        const numMatch = /^[0-9]+(?:\.[0-9]+)?(?=$|[\s;,])/.exec(code.slice(pos));
        if (numMatch) {
          pushToken(tokens, "number", numMatch[0]);
          pos += numMatch[0].length;
          continue;
        }
      }
    } else if (group === "sql") {
      if (ch === "-" && code[pos + 1] === "-") {
        const end = scanToEOL(code, pos);
        pushToken(tokens, "comment", code.slice(pos, end));
        pos = end;
        continue;
      }
      if (ch === "/" && code[pos + 1] === "*") {
        const end = scanBlockComment(code, pos);
        pushToken(tokens, "comment", code.slice(pos, end));
        pos = end;
        continue;
      }
      if (ch === "'") {
        const end = scanSQLString(code, pos);
        pushToken(tokens, "string", code.slice(pos, end));
        pos = end;
        continue;
      }
      if (/[A-Za-z_]/.test(ch) && isWordBoundaryBefore(code, pos)) {
        const wordMatch = /^[A-Za-z_][A-Za-z0-9_]*/.exec(code.slice(pos));
        if (wordMatch) {
          const word = wordMatch[0];
          const end = pos + word.length;
          pushToken(tokens, SQL_KEYWORDS.has(word.toUpperCase()) && isWordBoundaryAfter(code, end) ? "keyword" : "plain", word);
          pos = end;
          continue;
        }
      }
      if (/[0-9]/.test(ch) && isWordBoundaryBefore(code, pos)) {
        const numMatch = /^[0-9]+(?:\.[0-9]+)?\b/.exec(code.slice(pos));
        if (numMatch) {
          pushToken(tokens, "number", numMatch[0]);
          pos += numMatch[0].length;
          continue;
        }
      }
    } else if (group === "prog") {
      if (ch === "/" && code[pos + 1] === "/") {
        const end = scanToEOL(code, pos);
        pushToken(tokens, "comment", code.slice(pos, end));
        pos = end;
        continue;
      }
      if (ch === "/" && code[pos + 1] === "*") {
        const end = scanBlockComment(code, pos);
        pushToken(tokens, "comment", code.slice(pos, end));
        pos = end;
        continue;
      }
      if (ch === "#" && (lang === "py" || lang === "python" || lang === "dockerfile")) {
        const end = scanToEOL(code, pos);
        pushToken(tokens, "comment", code.slice(pos, end));
        pos = end;
        continue;
      }
      if (ch === '"' || ch === "'" || ch === "`") {
        const end = scanQuoted(code, pos, ch, ch !== "`");
        pushToken(tokens, "string", code.slice(pos, end));
        pos = end;
        continue;
      }
      if (/[A-Za-z_]/.test(ch) && isWordBoundaryBefore(code, pos)) {
        const wordMatch = /^[A-Za-z_][A-Za-z0-9_]*/.exec(code.slice(pos));
        if (wordMatch) {
          const word = wordMatch[0];
          const end = pos + word.length;
          pushToken(tokens, PROG_KEYWORDS.has(word) && isWordBoundaryAfter(code, end) ? "keyword" : "plain", word);
          pos = end;
          continue;
        }
      }
      if (/[0-9]/.test(ch) && isWordBoundaryBefore(code, pos)) {
        const numMatch = /^(?:0x[0-9a-fA-F]+|[0-9]+(?:\.[0-9]+)?)\b/.exec(code.slice(pos));
        if (numMatch) {
          pushToken(tokens, "number", numMatch[0]);
          pos += numMatch[0].length;
          continue;
        }
      }
    }

    pushToken(tokens, "plain", ch);
    pos++;
  }

  return tokens;
}
