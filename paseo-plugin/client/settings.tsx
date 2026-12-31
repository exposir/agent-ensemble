import type { PluginSurfaceProps } from "@getpaseo/plugin/client";
import { useSettings } from "@getpaseo/plugin/client";
import {
  SettingsAction,
  SettingsCard,
  SettingsInput,
  SettingsSection,
  SettingsSwitch,
} from "@getpaseo/plugin/client/ui";
import React, { useEffect, useRef, useState } from "react";
import { Text, View } from "react-native";
import { DEFAULT_ENSEMBLE_URL, ensembleSettings, validateLoopbackBaseUrl } from "../shared/contracts";
import { textSize } from "./ui-kit";

function validateBaseUrl(value: string): string | null {
  const res = validateLoopbackBaseUrl(value);
  return res.ok ? null : res.error;
}

export function EnsembleSettingsScreen({ theme }: PluginSurfaceProps) {
  const settings = useSettings(ensembleSettings);
  const ready = settings.status === "ready";
  const savedBaseUrl = ready ? settings.values.baseUrl : DEFAULT_ENSEMBLE_URL;
  const revision = ready ? settings.revision : "";
  const [baseUrlDraft, setBaseUrlDraft] = useState<string>(savedBaseUrl);
  const [notice, setNotice] = useState<string | null>(null);
  const mountedRef = useRef(true);

  useEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
    };
  }, []);

  useEffect(() => {
    if (ready) setBaseUrlDraft(savedBaseUrl);
  }, [ready, savedBaseUrl, revision]);

  if (settings.status === "loading") {
    return (
      <View style={{ padding: 16 }}>
        <Text style={{ color: theme.colors.foregroundMuted, fontSize: textSize(theme, "base") }}>
          正在读取设置…
        </Text>
      </View>
    );
  }

  if (settings.status === "error") {
    return (
      <View style={{ padding: 16, gap: 10 }}>
        <Text
          style={{
            color: theme.colors.statusDanger,
            fontSize: textSize(theme, "base"),
            lineHeight: 20,
          }}
        >
          读取设置失败：{settings.error}
        </Text>
        <SettingsSection title="重试">
          <SettingsCard>
            <SettingsAction
              label="设置读取失败"
              hint="重新从宿主读取 Agent Ensemble 插件设置"
              actionLabel="重新加载"
              onPress={() => void settings.reload()}
            />
          </SettingsCard>
        </SettingsSection>
      </View>
    );
  }

  if (settings.status === "invalid") {
    return (
      <View style={{ padding: 16, gap: 10 }}>
        <Text
          style={{
            color: theme.colors.statusDanger,
            fontSize: textSize(theme, "base"),
            lineHeight: 20,
          }}
        >
          设置内容无效：{settings.error}
        </Text>
        <SettingsSection title="恢复">
          <SettingsCard>
            <SettingsAction
              label="重置为默认设置"
              hint="清除无效配置并恢复默认地址与通知偏好"
              actionLabel="重置"
              disabled={settings.saving}
              error={settings.saveError}
              onPress={() => {
                setNotice(null);
                void settings
                  .reset()
                  .then((ok) => {
                    if (mountedRef.current) setNotice(ok ? "已恢复默认设置" : null);
                  })
                  .catch(() => {});
              }}
            />
          </SettingsCard>
        </SettingsSection>
      </View>
    );
  }

  const { values, revision: currentRevision, saving, saveError } = settings;
  const urlError = validateBaseUrl(baseUrlDraft);
  const trimmedUrl = baseUrlDraft.trim();
  const dirty = trimmedUrl !== values.baseUrl;

  const saveValues = (next: typeof values, message: string) => {
    setNotice(null);
    void settings
      .save(next, currentRevision)
      .then((ok) => {
        if (mountedRef.current) setNotice(ok ? message : null);
      })
      .catch(() => {});
  };

  return (
    <View style={{ gap: 20 }}>
      <SettingsSection title="连接">
        <SettingsCard>
          <SettingsInput
            key={currentRevision}
            label="Agent Ensemble 地址"
            hint={`本机守护进程默认 ${DEFAULT_ENSEMBLE_URL}`}
            initialValue={values.baseUrl}
            placeholder={DEFAULT_ENSEMBLE_URL}
            disabled={saving}
            error={urlError}
            onChangeText={(text) => {
              setNotice(null);
              setBaseUrlDraft(text);
            }}
          />
          <SettingsAction
            label="保存地址"
            hint={dirty ? `将保存为 ${trimmedUrl}` : "地址未修改"}
            actionLabel={saving ? "保存中…" : "保存"}
            disabled={saving || urlError !== null || !dirty}
            error={saveError}
            onPress={() => {
              const checked = validateLoopbackBaseUrl(baseUrlDraft);
              if (!checked.ok) return;
              saveValues({ ...values, baseUrl: checked.normalized }, "地址已保存");
            }}
          />
        </SettingsCard>
      </SettingsSection>

      <SettingsSection title="通知">
        <SettingsCard>
          <SettingsSwitch
            label="任务完成时通知"
            hint="根会话收口或失败时推送通知（默认关闭）"
            value={values.notifyOnDone}
            disabled={saving}
            error={saveError}
            onValueChange={(notifyOnDone) => saveValues({ ...values, notifyOnDone }, "通知偏好已保存")}
          />
          <SettingsSwitch
            label="待审批时通知"
            hint="出现需要人工审批的操作时推送通知"
            value={values.notifyOnApproval}
            disabled={saving}
            error={saveError}
            onValueChange={(notifyOnApproval) => saveValues({ ...values, notifyOnApproval }, "通知偏好已保存")}
          />
        </SettingsCard>
      </SettingsSection>

      <SettingsSection title="重置">
        <SettingsCard>
          <SettingsAction
            label="恢复默认设置"
            hint={`地址恢复为 ${DEFAULT_ENSEMBLE_URL}，默认仅开启待审批通知`}
            actionLabel={saving ? "处理中…" : "重置"}
            disabled={saving}
            error={saveError}
            onPress={() => {
              setNotice(null);
              void settings.reset().then((ok) => setNotice(ok ? "已恢复默认设置" : null));
            }}
          />
        </SettingsCard>
      </SettingsSection>

      {notice ? (
        <Text style={{ color: theme.colors.statusSuccess, fontSize: textSize(theme, "sm") }}>{notice}</Text>
      ) : null}
    </View>
  );
}
