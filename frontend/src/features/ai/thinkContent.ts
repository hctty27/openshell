export interface SplitThinkResult {
  thinking: string;
  answer: string;
  thinkingInProgress: boolean;
}

const FENCE_OPEN = /^\s{0,3}(`{3,}|~{3,})/;

function matchTagAt(line: string, index: number, tag: string): boolean {
  if (index + tag.length > line.length) return false;
  return line.slice(index, index + tag.length).toLowerCase() === tag;
}

function findInlineCodeClose(line: string, startAfterOpen: number, tickLen: number): number {
  let i = startAfterOpen;
  while (i < line.length) {
    if (line[i] === "`") {
      let run = 0;
      while (i + run < line.length && line[i + run] === "`") run++;
      if (run === tickLen) return i + run;
      i += run;
      continue;
    }
    i++;
  }
  return -1;
}

export function splitThinkContent(content: string, reasoningContent?: string): SplitThinkResult {
  const preReason = reasoningContent?.trim() ?? "";
  if (!content) {
    return {
      thinking: preReason,
      answer: "",
      thinkingInProgress: false,
    };
  }

  const thinkParts: string[] = preReason ? [preReason] : [];
  let inThink = false;
  let currentThink = "";
  let extractedCount = 0;
  let answer = "";

  let fenceChar = "";
  let fenceLen = 0;

  let lineStart = 0;
  while (lineStart <= content.length) {
    if (lineStart === content.length) break;
    const nl = content.indexOf("\n", lineStart);
    const hasNL = nl !== -1;
    const rawLine = hasNL ? content.slice(lineStart, nl) : content.slice(lineStart);
    const lineEndSep = hasNL ? "\n" : "";
    lineStart = hasNL ? nl + 1 : content.length;

    const cleanLine = rawLine.endsWith("\r") ? rawLine.slice(0, -1) : rawLine;

    if (fenceChar) {
      const closeRe = new RegExp(`^\\s{0,3}${fenceChar}{${fenceLen},}\\s*$`);
      if (closeRe.test(cleanLine)) {
        fenceChar = "";
        fenceLen = 0;
      }
      if (inThink) currentThink += rawLine + lineEndSep;
      else answer += rawLine + lineEndSep;
      continue;
    }

    const fenceMatch = FENCE_OPEN.exec(cleanLine);
    if (fenceMatch) {
      const marker = fenceMatch[1];
      const nextChar = marker[0];
      // Backtick info strings may not contain backticks (CommonMark fenced code rule).
      const afterMarker = cleanLine.slice(fenceMatch[0].length);
      if (nextChar !== "`" || !afterMarker.includes("`")) {
        fenceChar = nextChar;
        fenceLen = marker.length;
        if (inThink) currentThink += rawLine + lineEndSep;
        else answer += rawLine + lineEndSep;
        continue;
      }
    }

    let i = 0;
    while (i < rawLine.length) {
      if (rawLine[i] === "`") {
        let tickLen = 0;
        while (i + tickLen < rawLine.length && rawLine[i + tickLen] === "`") tickLen++;
        const closePos = findInlineCodeClose(rawLine, i + tickLen, tickLen);
        if (closePos !== -1) {
          const span = rawLine.slice(i, closePos);
          if (inThink) currentThink += span;
          else answer += span;
          i = closePos;
          continue;
        }
        const rawTicks = rawLine.slice(i, i + tickLen);
        if (inThink) currentThink += rawTicks;
        else answer += rawTicks;
        i += tickLen;
        continue;
      }

      if (!inThink && matchTagAt(rawLine, i, "<think>")) {
        inThink = true;
        extractedCount++;
        i += 7;
        continue;
      }
      if (inThink && matchTagAt(rawLine, i, "</think>")) {
        const trimmed = currentThink.trim();
        if (trimmed) thinkParts.push(trimmed);
        currentThink = "";
        inThink = false;
        i += 8;
        continue;
      }

      if (inThink) currentThink += rawLine[i];
      else answer += rawLine[i];
      i++;
    }

    if (inThink) currentThink += lineEndSep;
    else answer += lineEndSep;
  }

  let thinkingInProgress = false;
  if (inThink) {
    thinkingInProgress = true;
    const trimmed = currentThink.trim();
    if (trimmed) thinkParts.push(trimmed);
  }

  const finalAnswer = extractedCount > 0 ? answer.replace(/^(?:[ \t]*\r?\n)+/, "") : content;
  return {
    thinking: thinkParts.join("\n\n"),
    answer: finalAnswer,
    thinkingInProgress,
  };
}
