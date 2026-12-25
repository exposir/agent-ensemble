// [INPUT]: 依赖 vitest 与 ./attachments 导出的附件提示词编解码纯函数
// [OUTPUT]: 覆盖 fmtFileSize、appendAttachmentsToPrompt 与 extractAttachmentsFromPrompt 的边界单测套件
// [POS]: web/src/lib 的附件模块单元测试，验证文件大小刻度、尾部块拼装与多附件解析往返
// [PROTOCOL]: 变更时更新此头部，然后检查 AGENTS.md
import { describe, expect, it } from "vitest";

import type { AttachmentMeta } from "../types";
import {
  ATTACHMENTS_HEADER,
  appendAttachmentsToPrompt,
  extractAttachmentsFromPrompt,
  fmtFileSize,
} from "./attachments";

function meta(overrides: Partial<AttachmentMeta> = {}): AttachmentMeta {
  return {
    id: "att_1",
    name: "screenshot.png",
    stored_name: "att_1_screenshot.png",
    path: "/Users/expo/.ensemble/attachments/att_1_screenshot.png",
    mime_type: "image/png",
    size: 142 * 1024,
    is_image: true,
    url: "/api/attachments/att_1_screenshot.png",
    ...overrides,
  };
}

describe("attachments helpers", () => {
  it("fmtFileSize covers byte, KB and MB boundaries", () => {
    expect(fmtFileSize(0)).toBe("0 B");
    expect(fmtFileSize(512)).toBe("512 B");
    expect(fmtFileSize(1024)).toBe("1 KB");
    expect(fmtFileSize(1536)).toBe("1.5 KB");
    expect(fmtFileSize(2.5 * 1024 * 1024)).toBe("2.5 MB");
    expect(fmtFileSize(-10)).toBe("0 B");
  });

  it("appendAttachmentsToPrompt keeps empty arrays and empty text clean", () => {
    expect(appendAttachmentsToPrompt("", [])).toBe("");
    expect(appendAttachmentsToPrompt("  plain prompt  ", [])).toBe(
      "plain prompt",
    );

    const block = appendAttachmentsToPrompt("", [meta()]);
    expect(block).toBe(
      `${ATTACHMENTS_HEADER}\n- [image] screenshot.png (\`image/png\`, 142 KB) | url:/api/attachments/att_1_screenshot.png | path:\`/Users/expo/.ensemble/attachments/att_1_screenshot.png\``,
    );

    const withText = appendAttachmentsToPrompt("Inspect this", [
      meta(),
      meta({
        id: "att_2",
        name: "report.pdf",
        stored_name: "att_2_report.pdf",
        path: "/Users/expo/.ensemble/attachments/att_2_report.pdf",
        mime_type: "application/pdf",
        size: 1536,
        is_image: false,
        url: "/api/attachments/att_2_report.pdf",
      }),
    ]);
    expect(withText.startsWith("Inspect this\n\n" + ATTACHMENTS_HEADER)).toBe(
      true,
    );
    expect(withText).toContain(
      "- [file] report.pdf (`application/pdf`, 1.5 KB) | url:/api/attachments/att_2_report.pdf | path:`/Users/expo/.ensemble/attachments/att_2_report.pdf`",
    );
  });

  it("extractAttachmentsFromPrompt round-trips multiple images and documents with unicode and spaces", () => {
    const attachments: AttachmentMeta[] = [
      meta({
        id: "att_img_1",
        name: "截图 2026 01.png",
        stored_name: "att_img_1_截图_2026_01.png",
        path: "/Users/expo/我的 项目/attachments/att_img_1_截图_2026_01.png",
        url: "/api/attachments/att_img_1_截图_2026_01.png",
      }),
      meta({
        id: "att_img_2",
        name: "架构 图.webp",
        stored_name: "att_img_2_架构_图.webp",
        path: "/Users/expo/我的 项目/attachments/att_img_2_架构_图.webp",
        mime_type: "image/webp",
        size: 2.5 * 1024 * 1024,
        url: "/api/attachments/att_img_2_架构_图.webp",
      }),
      meta({
        id: "att_doc_1",
        name: "需求 文档.pdf",
        stored_name: "att_doc_1_需求_文档.pdf",
        path: "/Users/expo/我的 项目/attachments/att_doc_1_需求_文档.pdf",
        mime_type: "application/pdf",
        size: 1536,
        is_image: false,
        url: "/api/attachments/att_doc_1_需求_文档.pdf",
      }),
      meta({
        id: "att_doc_2",
        name: "notes and plan.md",
        stored_name: "att_doc_2_notes_and_plan.md",
        path: "/Users/expo/我的 项目/attachments/att_doc_2_notes_and_plan.md",
        mime_type: "text/markdown",
        size: 512,
        is_image: false,
        url: "/api/attachments/att_doc_2_notes_and_plan.md",
      }),
    ];
    const original = "请交叉核对这两张图和两份材料";
    const prompt = appendAttachmentsToPrompt(original, attachments);
    const parsed = extractAttachmentsFromPrompt(prompt);

    expect(parsed.cleanText).toBe(original);
    expect(parsed.attachments).toEqual([
      {
        kind: "image",
        name: "截图 2026 01.png",
        meta: "image/png, 142 KB",
        url: "/api/attachments/att_img_1_截图_2026_01.png",
        path: "/Users/expo/我的 项目/attachments/att_img_1_截图_2026_01.png",
      },
      {
        kind: "image",
        name: "架构 图.webp",
        meta: "image/webp, 2.5 MB",
        url: "/api/attachments/att_img_2_架构_图.webp",
        path: "/Users/expo/我的 项目/attachments/att_img_2_架构_图.webp",
      },
      {
        kind: "file",
        name: "需求 文档.pdf",
        meta: "application/pdf, 1.5 KB",
        url: "/api/attachments/att_doc_1_需求_文档.pdf",
        path: "/Users/expo/我的 项目/attachments/att_doc_1_需求_文档.pdf",
      },
      {
        kind: "file",
        name: "notes and plan.md",
        meta: "text/markdown, 512 B",
        url: "/api/attachments/att_doc_2_notes_and_plan.md",
        path: "/Users/expo/我的 项目/attachments/att_doc_2_notes_and_plan.md",
      },
    ]);
  });

  it("extractAttachmentsFromPrompt leaves plain prompts untouched and tolerates malformed blocks", () => {
    const plain = "plain text without attachments\nsecond line";
    expect(extractAttachmentsFromPrompt(plain)).toEqual({
      cleanText: plain,
      attachments: [],
    });
    expect(extractAttachmentsFromPrompt("")).toEqual({
      cleanText: "",
      attachments: [],
    });

    const headerOnly = `hello\n\n${ATTACHMENTS_HEADER}`;
    expect(extractAttachmentsFromPrompt(headerOnly)).toEqual({
      cleanText: headerOnly,
      attachments: [],
    });

    const broken = `hello\n\n${ATTACHMENTS_HEADER}\n- [image] broken line without separators`;
    expect(extractAttachmentsFromPrompt(broken)).toEqual({
      cleanText: broken,
      attachments: [],
    });

    const partial = `hello\n\n${ATTACHMENTS_HEADER}\n- [image] ok.png (\`image/png\`, 1 KB) | url:/api/attachments/ok.png | path:\`/tmp/ok.png\`\n- [file] malformed`;
    const parsed = extractAttachmentsFromPrompt(partial);
    expect(parsed.cleanText).toBe("hello");
    expect(parsed.attachments).toEqual([
      {
        kind: "image",
        name: "ok.png",
        meta: "image/png, 1 KB",
        url: "/api/attachments/ok.png",
        path: "/tmp/ok.png",
      },
    ]);
  });
});
