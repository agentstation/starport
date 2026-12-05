// Starport's own oxlint rules (DESIGN.md is the source of truth).
//
// text-4-disabled-only: Text 4 fails WCAG AA on every ground, so DESIGN.md
// keeps it for disabled controls alone. A class token that paints text in
// Text 4 must carry a disabled variant (disabled:, aria-disabled:,
// data-disabled:, group-disabled:, peer-disabled:, data-[disabled]:, and so
// on). Readable secondary text uses Text 3.
//
// The rule reads every string literal and template chunk, because class
// lists also live in constants and cva tables, not only in className. Test
// files name the token on purpose, so the rule skips them.
//
// table-primitive: a table outside src/components/ui composes the Table
// parts in components/ui/table.tsx, which own the table's styling and give
// each column header scope="col". The rule reports a raw table, thead,
// tbody, tfoot, tr, th, td, or caption element. The console config turns it
// off inside src/components/ui, where the parts render those elements.

const UTILITY = /^text-text-4(?:\/\d+)?$/;
const HINT = /text-text-4/;
const TEST_FILE = /\.test\.[cm]?[jt]sx?$/;

/** Splits a class token into its variants and its utility, outside brackets. */
function splitVariants(token) {
  const parts = [];
  let depth = 0;
  let start = 0;
  for (let i = 0; i < token.length; i++) {
    const ch = token[i];
    if (ch === "[" || ch === "(") depth++;
    else if (ch === "]" || ch === ")") depth--;
    else if (ch === ":" && depth === 0) {
      parts.push(token.slice(start, i));
      start = i + 1;
    }
  }
  const utility = token.slice(start).replace(/^!/, "").replace(/!$/, "");
  return { variants: parts, utility };
}

/** Returns each class token in text that paints Text 4 outside a disabled state. */
export function readableText4Tokens(text) {
  const found = [];
  for (const token of text.split(/\s+/)) {
    if (!token) continue;
    const { variants, utility } = splitVariants(token);
    if (!UTILITY.test(utility)) continue;
    if (variants.some((variant) => variant.includes("disabled"))) continue;
    found.push(token);
  }
  return found;
}

const text4DisabledOnly = {
  meta: {
    type: "problem",
    docs: {
      description: "Keep Text 4 for disabled controls; readable text uses Text 3 (DESIGN.md Accessibility).",
    },
    schema: [],
    messages: {
      readableText4:
        '"{{token}}" paints readable text in Text 4, which fails AA. Use text-text-3, or scope it to a disabled state such as disabled:{{utility}}.',
    },
  },
  create(context) {
    const filename = context.filename ?? context.getFilename?.() ?? "";
    if (TEST_FILE.test(filename)) return {};
    function check(node, text) {
      if (typeof text !== "string" || !HINT.test(text)) return;
      for (const token of readableText4Tokens(text)) {
        context.report({
          node,
          messageId: "readableText4",
          data: { token, utility: splitVariants(token).utility },
        });
      }
    }
    return {
      Literal(node) {
        check(node, node.value);
      },
      TemplateElement(node) {
        check(node, node.value?.cooked ?? node.value?.raw);
      },
    };
  },
};

const TABLE_ELEMENTS = new Set(["table", "thead", "tbody", "tfoot", "tr", "th", "td", "caption"]);

const tablePrimitive = {
  meta: {
    type: "problem",
    docs: {
      description: "Build a plain table from the Table parts in components/ui/table.tsx (DESIGN.md Tables).",
    },
    schema: [],
    messages: {
      rawTable:
        "Raw <{{element}}> outside src/components/ui. Use the Table parts from @/components/ui/table, which own the table's styling and column scopes.",
    },
  },
  create(context) {
    return {
      JSXOpeningElement(node) {
        const name = node.name;
        if (name?.type !== "JSXIdentifier" || !TABLE_ELEMENTS.has(name.name)) return;
        context.report({ node, messageId: "rawTable", data: { element: name.name } });
      },
    };
  },
};

export default {
  meta: { name: "starport" },
  rules: {
    "table-primitive": tablePrimitive,
    "text-4-disabled-only": text4DisabledOnly,
  },
};
