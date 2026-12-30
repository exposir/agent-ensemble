import type { PluginTheme } from "@getpaseo/plugin";
import { Icon, ScrollView, TextInput } from "@getpaseo/plugin/client/ui";
import React, { useEffect, useMemo, useRef, useState } from "react";
import { Pressable, Text, View } from "react-native";
import type { Project, Run } from "../shared/contracts";
import {
  clearRememberedNewRunGoalDraft,
  getRememberedNewRunFormPrefs,
  rememberNewRunFormPrefs,
  sortProjectsByActivity,
  type NewRunAgent,
  type NewRunMode,
  type NewRunSandbox,
} from "../shared/helpers";
import { ChoiceChip, ConsoleButton, textSize } from "./ui-kit";
import { errorText, useEnsembleActions } from "./use-ensemble";

export interface NewRunFormProps {
  theme: PluginTheme;
  compact: boolean;
  projects: Project[];
  runs?: Run[];
  defaultProjectId?: string | null;
  presetGoal?: string;
  onCreated: (run: Run) => void;
  onCancel?: () => void;
}

const MODE_OPTIONS = [
  { value: "swarm", label: "无组长蜂群", hint: "入口自动编队 · 全员默认 agy / Neon High 自治协作 · 收官结构化终稿" },
  { value: "team", label: "组长协作", hint: "组长编排拆解 · 全员默认 agy / Neon High 并行落地" },
] as const;

const WORKER_OPTIONS = [
  { value: 0, label: "自动" },
  { value: 2, label: "2" },
  { value: 3, label: "3" },
  { value: 4, label: "4" },
  { value: 6, label: "6" },
] as const;

const AGENT_OPTIONS = [
  { value: "", label: "agy 默认" },
  { value: "claude", label: "claude" },
  { value: "codex", label: "codex" },
] as const;

const MODEL_OPTIONS = [
  { value: "", label: "Neon High 默认" },
  { value: "gemini-4-neon-xhigh", label: "XHigh" },
  { value: "gemini-4-neon-medium", label: "Medium" },
  { value: "group/deepseek1214", label: "DeepSeek 1214" },
] as const;

const SANDBOX_OPTIONS = [
  { value: "", label: "隔离分支" },
  { value: "readonly", label: "只读调研" },
] as const;

function resolveInitialProjectId(projects: Project[], preferred?: string | null): string {
  if (preferred && projects.some((p) => p.id === preferred)) return preferred;
  return projects[0]?.id ?? "";
}

function FieldTitle({ theme, children }: { theme: PluginTheme; children: string }) {
  return (
    <Text style={{ color: theme.colors.foreground, fontSize: textSize(theme, "sm"), fontWeight: "700" }}>
      {children}
    </Text>
  );
}

function HintText({ theme, children }: { theme: PluginTheme; children: string }) {
  return (
    <Text style={{ color: theme.colors.foregroundMuted, fontSize: textSize(theme, "sm"), lineHeight: 18 }}>
      {children}
    </Text>
  );
}

export function NewRunForm({
  theme,
  compact,
  projects,
  runs = [],
  defaultProjectId,
  presetGoal,
  onCreated,
  onCancel,
}: NewRunFormProps) {
  const { createRun } = useEnsembleActions();
  const sortedProjects = useMemo(() => sortProjectsByActivity(projects, runs), [projects, runs]);
  const [projectId, setProjectId] = useState<string>(() =>
    resolveInitialProjectId(
      sortedProjects.map((x) => x.project),
      defaultProjectId,
    ),
  );
  const [projectSearch, setProjectSearch] = useState("");
  const [showProjectSearch, setShowProjectSearch] = useState(false);
  const [showAdvanced, setShowAdvanced] = useState<boolean>(() => getRememberedNewRunFormPrefs().showAdvanced);
  const [mode, setMode] = useState<NewRunMode>(() => getRememberedNewRunFormPrefs().mode);
  const [workers, setWorkers] = useState<number>(() => getRememberedNewRunFormPrefs().workers);
  const [agent, setAgent] = useState<NewRunAgent>(() => getRememberedNewRunFormPrefs().agent);
  const [model, setModel] = useState<string>(() => getRememberedNewRunFormPrefs().model);
  const [sandbox, setSandbox] = useState<NewRunSandbox>(() => getRememberedNewRunFormPrefs().sandbox);
  const [goal, setGoal] = useState<string>(() => presetGoal ?? getRememberedNewRunFormPrefs().goalDraft);
  const [submitError, setSubmitError] = useState<string | null>(null);
  const lastDefaultProjectRef = useRef<string | null | undefined>(defaultProjectId);

  useEffect(() => {
    if (defaultProjectId !== lastDefaultProjectRef.current) {
      lastDefaultProjectRef.current = defaultProjectId;
      if (defaultProjectId && projects.some((p) => p.id === defaultProjectId)) {
        setProjectId(defaultProjectId);
      }
    }
  }, [defaultProjectId, projects]);

  useEffect(() => {
    if (!projects.some((p) => p.id === projectId)) {
      setProjectId(
        resolveInitialProjectId(
          sortedProjects.map((x) => x.project),
          defaultProjectId,
        ),
      );
    }
  }, [projects, sortedProjects, projectId, defaultProjectId]);

  useEffect(() => {
    if (presetGoal !== undefined) {
      setGoal(presetGoal);
      rememberNewRunFormPrefs({ goalDraft: presetGoal });
    }
  }, [presetGoal]);

  const filteredProjects = useMemo(() => {
    const q = projectSearch.trim().toLowerCase();
    if (!q) return sortedProjects;
    return sortedProjects.filter(
      ({ project }) => project.name.toLowerCase().includes(q) || project.path.toLowerCase().includes(q),
    );
  }, [sortedProjects, projectSearch]);

  const selectedProject = projects.find((p) => p.id === projectId) ?? null;

  const handleModeChange = (nextMode: NewRunMode) => {
    const next = rememberNewRunFormPrefs({ mode: nextMode });
    setMode(next.mode);
  };

  const handleWorkersChange = (nextWorkers: number) => {
    const next = rememberNewRunFormPrefs({ workers: nextWorkers });
    setWorkers(next.workers);
  };

  const handleAgentChange = (nextAgent: NewRunAgent) => {
    const next = rememberNewRunFormPrefs({ agent: nextAgent });
    setAgent(next.agent);
    setModel(next.model);
  };

  const handleModelChange = (nextModel: string) => {
    const next = rememberNewRunFormPrefs({ model: nextModel });
    setModel(next.model);
    setAgent(next.agent);
  };

  const handleSandboxChange = (nextSandbox: NewRunSandbox) => {
    const next = rememberNewRunFormPrefs({ sandbox: nextSandbox });
    setSandbox(next.sandbox);
  };

  const handleToggleAdvanced = () => {
    const next = rememberNewRunFormPrefs({ showAdvanced: !showAdvanced });
    setShowAdvanced(next.showAdvanced);
  };

  const handleGoalChange = (nextGoal: string) => {
    setGoal(nextGoal);
    rememberNewRunFormPrefs({ goalDraft: nextGoal });
  };

  const submit = () => {
    if (!projectId) {
      setSubmitError("请先选择一个目标工作区");
      return;
    }
    const text = goal.trim();
    if (!text) {
      setSubmitError("请输入任务目标");
      return;
    }
    setSubmitError(null);
    void createRun
      .mutateAsync({
        projectId,
        mode,
        goal: text,
        workers: mode === "swarm" ? workers : undefined,
        agentCli: agent || undefined,
        model: model || undefined,
        sandboxMode: sandbox || undefined,
      })
      .then((result) => {
        clearRememberedNewRunGoalDraft();
        setGoal("");
        onCreated(result.run);
      })
      .catch((err) => {
        setSubmitError(errorText(err));
      });
  };

  const defaultModelLabel =
    agent === "claude" ? "DeepSeek 默认" : agent === "codex" ? "Codex 默认" : "Neon High 默认";
  const agentSummary = AGENT_OPTIONS.find((o) => o.value === agent)?.label ?? agent;
  const modelSummary =
    model === "" ? defaultModelLabel : (MODEL_OPTIONS.find((o) => o.value === model)?.label ?? model);
  const sandboxSummary = SANDBOX_OPTIONS.find((o) => o.value === sandbox)?.label ?? sandbox;
  const workerSummary = workers === 0 ? "自动人数" : `${workers} 工蜂`;

  return (
    <ScrollView
      style={{ flex: 1, backgroundColor: theme.colors.surface0 }}
      contentContainerStyle={{ padding: compact ? 12 : 16, gap: 12, paddingBottom: 28 }}
    >
      <View style={{ flexDirection: "row", alignItems: "center", gap: 8 }}>
        <Icon name="Plus" size={16} color={theme.colors.accent} />
        <Text style={{ color: theme.colors.foreground, fontSize: textSize(theme, "lg"), fontWeight: "700", flex: 1 }}>
          新建会话
        </Text>
        {onCancel ? (
          <ConsoleButton theme={theme} compact={false} label="取消" icon="X" tone="neutral" onPress={onCancel} />
        ) : null}
      </View>

      <View style={{ gap: 6 }}>
        <View style={{ flexDirection: "row", alignItems: "center", justifyContent: "space-between", gap: 8 }}>
          <FieldTitle theme={theme}>
            {selectedProject ? `工作区：${selectedProject.name}` : "目标工作区"}
          </FieldTitle>
          {projects.length > 6 ? (
            <Pressable
              accessibilityRole="button"
              onPress={() => setShowProjectSearch((v) => !v)}
              style={{ paddingHorizontal: 8, paddingVertical: 4, borderRadius: 6, backgroundColor: theme.colors.surface1 }}
            >
              <Text style={{ color: theme.colors.accent, fontSize: textSize(theme, "sm"), fontWeight: "600" }}>
                {showProjectSearch ? "收起筛选" : `搜索 (${projects.length})`}
              </Text>
            </Pressable>
          ) : null}
        </View>
        {showProjectSearch ? (
          <TextInput
            value={projectSearch}
            onChangeText={setProjectSearch}
            placeholder="输入工作区名过滤…"
            placeholderTextColor={theme.colors.foregroundMuted}
            style={{
              minHeight: 36,
              paddingHorizontal: 10,
              paddingVertical: 6,
              borderRadius: 8,
              borderWidth: 1,
              borderColor: theme.colors.border,
              backgroundColor: theme.colors.surface1,
              color: theme.colors.foreground,
              fontSize: textSize(theme, "sm"),
            }}
          />
        ) : null}
        {projects.length === 0 ? (
          <HintText theme={theme}>尚无已注册工作区，请先在 Agent Ensemble 中注册项目。</HintText>
        ) : (
          <ScrollView horizontal showsHorizontalScrollIndicator={false} contentContainerStyle={{ gap: 6 }}>
            {filteredProjects.map(({ project, runCount }) => (
              <ChoiceChip
                key={project.id}
                theme={theme}
                compact={false}
                label={runCount > 0 ? `${project.name} (${runCount})` : project.name}
                selected={projectId === project.id}
                onPress={() => setProjectId(project.id)}
              />
            ))}
          </ScrollView>
        )}
      </View>

      <View style={{ gap: 6 }}>
        <FieldTitle theme={theme}>任务目标</FieldTitle>
        <TextInput
          value={goal}
          onChangeText={handleGoalChange}
          multiline
          placeholder="直接描述要查证、分析或开发的目标…"
          placeholderTextColor={theme.colors.foregroundMuted}
          style={{
            minHeight: compact ? 104 : 112,
            paddingHorizontal: 10,
            paddingVertical: 8,
            borderRadius: 10,
            borderWidth: 1,
            borderColor: theme.colors.border,
            backgroundColor: theme.colors.surface1,
            color: theme.colors.foreground,
            fontSize: textSize(theme, "base"),
            lineHeight: 21,
          }}
        />
      </View>

      <View style={{ gap: 6 }}>
        <FieldTitle theme={theme}>协作模式</FieldTitle>
        <View style={{ flexDirection: "row", flexWrap: "wrap", gap: 6 }}>
          {MODE_OPTIONS.map((option) => (
            <ChoiceChip
              key={option.value}
              theme={theme}
              compact={false}
              label={option.label}
              selected={mode === option.value}
              onPress={() => handleModeChange(option.value)}
            />
          ))}
        </View>
        <HintText theme={theme}>{mode === "swarm" ? MODE_OPTIONS[0].hint : MODE_OPTIONS[1].hint}</HintText>
      </View>

      <Pressable
        accessibilityRole="button"
        accessibilityState={{ expanded: showAdvanced }}
        onPress={handleToggleAdvanced}
        style={{
          paddingHorizontal: 10,
          paddingVertical: 8,
          borderRadius: 8,
          borderWidth: 1,
          borderColor: theme.colors.border,
          backgroundColor: theme.colors.surface1,
          flexDirection: "row",
          alignItems: "center",
          gap: 6,
        }}
      >
        <Icon name={showAdvanced ? "ChevronDown" : "ChevronRight"} size={14} color={theme.colors.foregroundMuted} />
        <Text
          numberOfLines={1}
          style={{ color: theme.colors.foregroundMuted, fontSize: textSize(theme, "sm"), flex: 1 }}
        >
          高级配置：{mode === "swarm" ? `${workerSummary} · ` : ""}
          {agentSummary} · {modelSummary} · {sandboxSummary}
        </Text>
      </Pressable>

      {showAdvanced ? (
        <View
          style={{
            padding: 10,
            borderRadius: 10,
            borderWidth: 1,
            borderColor: theme.colors.border,
            backgroundColor: theme.colors.surface1,
            gap: 10,
          }}
        >
          {mode === "swarm" ? (
            <View style={{ gap: 6 }}>
              <FieldTitle theme={theme}>工蜂数量</FieldTitle>
              <View style={{ flexDirection: "row", flexWrap: "wrap", gap: 6 }}>
                {WORKER_OPTIONS.map((option) => (
                  <ChoiceChip
                    key={option.value}
                    theme={theme}
                    compact={false}
                    label={option.label}
                    selected={workers === option.value}
                    onPress={() => handleWorkersChange(option.value)}
                  />
                ))}
              </View>
            </View>
          ) : null}

          <View style={{ gap: 6 }}>
            <FieldTitle theme={theme}>Agent 引擎（全员默认 agy）</FieldTitle>
            <View style={{ flexDirection: "row", flexWrap: "wrap", gap: 6 }}>
              {AGENT_OPTIONS.map((option) => (
                <ChoiceChip
                  key={option.value || "default"}
                  theme={theme}
                  compact={false}
                  label={option.label}
                  selected={agent === option.value}
                  onPress={() => handleAgentChange(option.value)}
                />
              ))}
            </View>
          </View>

          <View style={{ gap: 6 }}>
            <FieldTitle theme={theme}>模型（全员默认 Neon High）</FieldTitle>
            <View style={{ flexDirection: "row", flexWrap: "wrap", gap: 6 }}>
              {MODEL_OPTIONS.map((option) => (
                <ChoiceChip
                  key={option.value || "default"}
                  theme={theme}
                  compact={false}
                  label={option.label}
                  selected={model === option.value}
                  onPress={() => handleModelChange(option.value)}
                />
              ))}
            </View>
          </View>

          <View style={{ gap: 6 }}>
            <FieldTitle theme={theme}>沙盒隔离</FieldTitle>
            <View style={{ flexDirection: "row", flexWrap: "wrap", gap: 6 }}>
              {SANDBOX_OPTIONS.map((option) => (
                <ChoiceChip
                  key={option.value || "default"}
                  theme={theme}
                  compact={false}
                  label={option.label}
                  selected={sandbox === option.value}
                  onPress={() => handleSandboxChange(option.value)}
                />
              ))}
            </View>
          </View>
        </View>
      ) : null}

      {submitError || createRun.error ? (
        <Text style={{ color: theme.colors.statusDanger, fontSize: textSize(theme, "sm"), lineHeight: 18 }}>
          {submitError || errorText(createRun.error)}
        </Text>
      ) : null}

      <ConsoleButton
        theme={theme}
        compact={compact}
        fill
        tone="accent"
        icon="Play"
        busy={createRun.isPending}
        disabled={projects.length === 0 || !goal.trim()}
        label={
          mode === "swarm"
            ? workers === 0
              ? "启动无组长蜂群（自动编队）"
              : `启动无组长蜂群（${workers} 工蜂）`
            : "启动组长协作会话"
        }
        onPress={submit}
      />
    </ScrollView>
  );
}
