const RE2_UNICODE_PROPERTIES = new Set([
  'Any',
  'C',
  'Cc',
  'Cf',
  'Cn',
  'Co',
  'Cs',
  'L',
  'LC',
  'Ll',
  'Lm',
  'Lo',
  'Lt',
  'Lu',
  'M',
  'Mc',
  'Me',
  'Mn',
  'N',
  'Nd',
  'Nl',
  'No',
  'P',
  'Pc',
  'Pd',
  'Pe',
  'Pf',
  'Pi',
  'Po',
  'Ps',
  'S',
  'Sc',
  'Sk',
  'Sm',
  'So',
  'Z',
  'Zl',
  'Zp',
  'Zs',
  'Adlam',
  'Ahom',
  'Anatolian_Hieroglyphs',
  'Arabic',
  'Armenian',
  'Avestan',
  'Balinese',
  'Bamum',
  'Bassa_Vah',
  'Batak',
  'Bengali',
  'Bhaiksuki',
  'Bopomofo',
  'Brahmi',
  'Braille',
  'Buginese',
  'Buhid',
  'Canadian_Aboriginal',
  'Carian',
  'Caucasian_Albanian',
  'Chakma',
  'Cham',
  'Cherokee',
  'Chorasmian',
  'Common',
  'Coptic',
  'Cuneiform',
  'Cypriot',
  'Cypro_Minoan',
  'Cyrillic',
  'Deseret',
  'Devanagari',
  'Dives_Akuru',
  'Dogra',
  'Duployan',
  'Egyptian_Hieroglyphs',
  'Elbasan',
  'Elymaic',
  'Ethiopic',
  'Georgian',
  'Glagolitic',
  'Gothic',
  'Grantha',
  'Greek',
  'Gujarati',
  'Gunjala_Gondi',
  'Gurmukhi',
  'Han',
  'Hangul',
  'Hanifi_Rohingya',
  'Hanunoo',
  'Hatran',
  'Hebrew',
  'Hiragana',
  'Imperial_Aramaic',
  'Inherited',
  'Inscriptional_Pahlavi',
  'Inscriptional_Parthian',
  'Javanese',
  'Kaithi',
  'Kannada',
  'Katakana',
  'Kawi',
  'Kayah_Li',
  'Kharoshthi',
  'Khitan_Small_Script',
  'Khmer',
  'Khojki',
  'Khudawadi',
  'Lao',
  'Latin',
  'Lepcha',
  'Limbu',
  'Linear_A',
  'Linear_B',
  'Lisu',
  'Lycian',
  'Lydian',
  'Mahajani',
  'Makasar',
  'Malayalam',
  'Mandaic',
  'Manichaean',
  'Marchen',
  'Masaram_Gondi',
  'Medefaidrin',
  'Meetei_Mayek',
  'Mende_Kikakui',
  'Meroitic_Cursive',
  'Meroitic_Hieroglyphs',
  'Miao',
  'Modi',
  'Mongolian',
  'Mro',
  'Multani',
  'Myanmar',
  'Nabataean',
  'Nag_Mundari',
  'Nandinagari',
  'New_Tai_Lue',
  'Newa',
  'Nko',
  'Nushu',
  'Nyiakeng_Puachue_Hmong',
  'Ogham',
  'Ol_Chiki',
  'Old_Hungarian',
  'Old_Italic',
  'Old_North_Arabian',
  'Old_Permic',
  'Old_Persian',
  'Old_Sogdian',
  'Old_South_Arabian',
  'Old_Turkic',
  'Old_Uyghur',
  'Oriya',
  'Osage',
  'Osmanya',
  'Pahawh_Hmong',
  'Palmyrene',
  'Pau_Cin_Hau',
  'Phags_Pa',
  'Phoenician',
  'Psalter_Pahlavi',
  'Rejang',
  'Runic',
  'Samaritan',
  'Saurashtra',
  'Sharada',
  'Shavian',
  'Siddham',
  'SignWriting',
  'Sinhala',
  'Sogdian',
  'Sora_Sompeng',
  'Soyombo',
  'Sundanese',
  'Syloti_Nagri',
  'Syriac',
  'Tagalog',
  'Tagbanwa',
  'Tai_Le',
  'Tai_Tham',
  'Tai_Viet',
  'Takri',
  'Tamil',
  'Tangsa',
  'Tangut',
  'Telugu',
  'Thaana',
  'Thai',
  'Tibetan',
  'Tifinagh',
  'Tirhuta',
  'Toto',
  'Ugaritic',
  'Vai',
  'Vithkuqi',
  'Wancho',
  'Warang_Citi',
  'Yezidi',
  'Yi',
  'Zanabazar_Square',
]);

const RE2_SINGLE_CHAR_UNICODE = new Set(['C', 'L', 'M', 'N', 'P', 'S', 'Z']);

const RE2_POSIX_CLASSES = new Set([
  'alnum',
  'alpha',
  'ascii',
  'blank',
  'cntrl',
  'digit',
  'graph',
  'lower',
  'print',
  'punct',
  'space',
  'upper',
  'word',
  'xdigit',
]);

const SINGLE_CHAR_ESCAPES: Record<string, number> = {
  a: 0x07,
  f: 0x0c,
  n: 0x0a,
  r: 0x0d,
  t: 0x09,
  v: 0x0b,
};

type EscapeResult =
  | { kind: 'rune'; cp: number; next: number }
  | { kind: 'class'; next: number }
  | { kind: 'assert'; next: number }
  | null;

function isASCIIAlnumOrSpace(code: number): boolean {
  return (
    (code >= 0x30 && code <= 0x39) ||
    (code >= 0x41 && code <= 0x5a) ||
    (code >= 0x61 && code <= 0x7a) ||
    code === 0x20 ||
    code === 0x09 ||
    code === 0x0a ||
    code === 0x0d
  );
}

function isHexDigit(ch: string | undefined): boolean {
  return ch !== undefined && /^[0-9a-fA-F]$/.test(ch);
}

function isOctalDigit(ch: string | undefined): boolean {
  return ch !== undefined && ch >= '0' && ch <= '7';
}

function parseEscape(
  pattern: string,
  index: number,
  inClass: boolean,
): EscapeResult {
  if (index + 1 >= pattern.length) return null;
  const ch = pattern[index + 1];

  if (!inClass && (ch === 'A' || ch === 'z' || ch === 'b' || ch === 'B')) {
    return { kind: 'assert', next: index + 2 };
  }
  if (
    ch === 'd' ||
    ch === 'D' ||
    ch === 's' ||
    ch === 'S' ||
    ch === 'w' ||
    ch === 'W'
  ) {
    return { kind: 'class', next: index + 2 };
  }
  if (ch === 'p' || ch === 'P') {
    const start = index + 2;
    if (start >= pattern.length) return null;
    if (pattern[start] === '{') {
      const end = pattern.indexOf('}', start + 1);
      if (end < 0) return null;
      const rawName = pattern.slice(start + 1, end);
      const propName = rawName.startsWith('^') ? rawName.slice(1) : rawName;
      if (!RE2_UNICODE_PROPERTIES.has(propName)) return null;
      return { kind: 'class', next: end + 1 };
    }
    if (!RE2_SINGLE_CHAR_UNICODE.has(pattern[start])) return null;
    return { kind: 'class', next: start + 1 };
  }
  if (ch in SINGLE_CHAR_ESCAPES) {
    return { kind: 'rune', cp: SINGLE_CHAR_ESCAPES[ch], next: index + 2 };
  }
  if (ch === 'x') {
    if (pattern[index + 2] === '{') {
      const end = pattern.indexOf('}', index + 3);
      if (end <= index + 3) return null;
      const hex = pattern.slice(index + 3, end);
      if (!/^[0-9a-fA-F]+$/.test(hex)) return null;
      const cp = Number.parseInt(hex, 16);
      if (!Number.isFinite(cp) || cp > 0x10ffff) return null;
      return { kind: 'rune', cp, next: end + 1 };
    }
    if (!isHexDigit(pattern[index + 2]) || !isHexDigit(pattern[index + 3])) {
      return null;
    }
    return {
      kind: 'rune',
      cp: Number.parseInt(pattern.slice(index + 2, index + 4), 16),
      next: index + 4,
    };
  }
  if (isOctalDigit(ch)) {
    let val = Number.parseInt(ch, 8);
    let end = index + 2;
    let digits = 1;
    while (digits < 3 && end < pattern.length && isOctalDigit(pattern[end])) {
      const candidate = val * 8 + Number.parseInt(pattern[end], 8);
      if (candidate > 0o377) break;
      val = candidate;
      end++;
      digits++;
    }
    if (digits === 1 && ch !== '0') return null;
    return { kind: 'rune', cp: val, next: end };
  }

  const cp = pattern.codePointAt(index + 1);
  if (cp === undefined || isASCIIAlnumOrSpace(cp)) return null;
  return { kind: 'rune', cp, next: index + 1 + (cp > 0xffff ? 2 : 1) };
}

function parseClass(pattern: string, start: number): number {
  let i = start + 1;
  if (pattern[i] === '^') i++;
  if (i >= pattern.length) return -1;

  let first = true;
  const state: {
    prevAtom: 'none' | 'rune' | 'class';
    inRange: boolean;
    rangeLo: number;
  } = {
    prevAtom: 'none',
    inRange: false,
    rangeLo: 0,
  };

  const commit = (kind: 'rune' | 'class', cp = 0): boolean => {
    if (state.inRange) {
      if (kind !== 'rune' || cp < state.rangeLo) return false;
      state.inRange = false;
      state.prevAtom = 'none';
      return true;
    }
    state.prevAtom = kind;
    if (kind === 'rune') state.rangeLo = cp;
    return true;
  };

  while (i < pattern.length) {
    if (!first && pattern[i] === ']') {
      return i + 1;
    }
    first = false;

    if (pattern[i] === '[' && pattern[i + 1] === ':') {
      const end = pattern.indexOf(':]', i + 2);
      if (end < 0) return -1;
      const rawName = pattern.slice(i + 2, end);
      const name = rawName.startsWith('^') ? rawName.slice(1) : rawName;
      if (!RE2_POSIX_CLASSES.has(name)) return -1;
      if (!commit('class')) return -1;
      i = end + 2;
      continue;
    }

    if (
      pattern[i] === '-' &&
      state.prevAtom === 'rune' &&
      !state.inRange &&
      pattern[i + 1] !== undefined &&
      pattern[i + 1] !== ']'
    ) {
      state.inRange = true;
      i++;
      continue;
    }

    if (pattern[i] === '\\') {
      const esc = parseEscape(pattern, i, true);
      if (!esc || esc.kind === 'assert') return -1;
      if (!commit(esc.kind, esc.kind === 'rune' ? esc.cp : 0)) return -1;
      i = esc.next;
      continue;
    }

    const cp = pattern.codePointAt(i);
    if (cp === undefined) return -1;
    if (!commit('rune', cp)) return -1;
    i += cp > 0xffff ? 2 : 1;
  }

  return -1;
}

function tryParseRepeat(
  pattern: string,
  index: number,
): { next: number; valid: boolean } | null {
  let i = index + 1;
  const minStart = i;
  while (i < pattern.length && pattern[i] >= '0' && pattern[i] <= '9') {
    i++;
  }
  if (i === minStart) return null;
  const min = Number.parseInt(pattern.slice(minStart, i), 10);

  let max: number | null = min;
  if (pattern[i] === ',') {
    i++;
    const maxStart = i;
    while (i < pattern.length && pattern[i] >= '0' && pattern[i] <= '9') {
      i++;
    }
    max =
      i === maxStart ? null : Number.parseInt(pattern.slice(maxStart, i), 10);
  }
  if (pattern[i] !== '}') return null;

  const valid =
    Number.isFinite(min) &&
    min <= 1000 &&
    (max === null || (Number.isFinite(max) && max <= 1000 && min <= max));
  return { next: i + 1, valid };
}

function parseGroupPrefix(
  pattern: string,
  start: number,
): { mode: 'group' | 'flags'; next: number } | null {
  let i = start + 1;
  if (pattern[i] !== '?') {
    return { mode: 'group', next: i };
  }
  i++;
  if (pattern[i] === ':') {
    return { mode: 'group', next: i + 1 };
  }
  if (pattern[i] === '<' || (pattern[i] === 'P' && pattern[i + 1] === '<')) {
    const lt = pattern[i] === '<' ? i : i + 1;
    const gt = pattern.indexOf('>', lt + 1);
    if (gt <= lt + 1) return null;
    const name = pattern.slice(lt + 1, gt);
    if (!/^[A-Za-z0-9_]+$/.test(name)) return null;
    return { mode: 'group', next: gt + 1 };
  }

  let sawPosFlag = false;
  let sawNegFlag = false;
  let negated = false;
  while (i < pattern.length) {
    const ch = pattern[i];
    if (ch === 'i' || ch === 'm' || ch === 's' || ch === 'U') {
      if (negated) sawNegFlag = true;
      else sawPosFlag = true;
      i++;
      continue;
    }
    if (ch === '-' && !negated) {
      negated = true;
      i++;
      continue;
    }
    break;
  }
  if ((!sawPosFlag && !sawNegFlag) || (negated && !sawNegFlag)) {
    return null;
  }
  if (pattern[i] === ':') {
    return { mode: 'group', next: i + 1 };
  }
  if (pattern[i] === ')') {
    return { mode: 'flags', next: i + 1 };
  }
  return null;
}

function parsePattern(
  pattern: string,
  start: number,
  inGroup: boolean,
): number {
  let i = start;
  let lastRepeatable = false;

  while (i < pattern.length) {
    const ch = pattern[i];
    if (ch === '|') {
      lastRepeatable = false;
      i++;
      continue;
    }
    if (ch === ')') {
      return inGroup ? i + 1 : -1;
    }
    if (ch === '*' || ch === '+' || ch === '?') {
      if (!lastRepeatable) return -1;
      i++;
      if (pattern[i] === '?') i++;
      lastRepeatable = false;
      continue;
    }
    if (ch === '{') {
      const repeat = tryParseRepeat(pattern, i);
      if (repeat !== null) {
        if (!lastRepeatable || !repeat.valid) return -1;
        i = repeat.next;
        if (pattern[i] === '?') i++;
        lastRepeatable = false;
        continue;
      }
      lastRepeatable = true;
      i++;
      continue;
    }
    if (ch === '[') {
      const next = parseClass(pattern, i);
      if (next < 0) return -1;
      lastRepeatable = true;
      i = next;
      continue;
    }
    if (ch === '(') {
      const group = parseGroupPrefix(pattern, i);
      if (!group) return -1;
      if (group.mode === 'flags') {
        lastRepeatable = false;
        i = group.next;
        continue;
      }
      const next = parsePattern(pattern, group.next, true);
      if (next < 0) return -1;
      lastRepeatable = true;
      i = next;
      continue;
    }
    if (ch === '\\') {
      if (pattern[i + 1] === 'Q') {
        const end = pattern.indexOf('\\E', i + 2);
        const literalLen = end < 0 ? pattern.length - (i + 2) : end - (i + 2);
        lastRepeatable = literalLen > 0;
        i = end < 0 ? pattern.length : end + 2;
        continue;
      }
      const esc = parseEscape(pattern, i, false);
      if (!esc) return -1;
      lastRepeatable = true;
      i = esc.next;
      continue;
    }

    const cp = pattern.codePointAt(i);
    if (cp === undefined) return -1;
    lastRepeatable = true;
    i += cp > 0xffff ? 2 : 1;
  }

  return inGroup ? -1 : i;
}

/** Validates whether `pattern` conforms to the Go `regexp/syntax.Perl` (RE2) grammar. */
export function isValidRE2Pattern(pattern: string): boolean {
  return parsePattern(pattern, 0, false) === pattern.length;
}
