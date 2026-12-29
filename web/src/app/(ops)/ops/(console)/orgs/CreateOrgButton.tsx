"use client";

import { useState } from "react";
import { useRouter } from "next/navigation";
import { Button } from "@heroui/react";
import {
  FormField,
  Modal,
  Spinner,
  ErrorAlert,
} from "@/components/ui";
import {
  OneTimeSecret,
  useOpsAction,
} from "@/components/ops";
import type { OpsOrgCreatedResponse } from "@/lib/opsModel";

/**
 * "开通 Organization" dialog (ops-console §4.2, §5): name + first Owner email.
 * On success the dialog replaces the form with the one-time invite link and
 * token (copy buttons, offline delivery note, shown only once). Closing the
 * dialog clears the secret and refreshes the org list.
 */
export function CreateOrgButton() {
  const router = useRouter();
  const action = useOpsAction();
  const { pending: submitting, error } = action;
  const [open, setOpen] = useState(false);
  const [name, setName] = useState("");
  const [ownerEmail, setOwnerEmail] = useState("");
  const [fieldErrors, setFieldErrors] = useState<Record<string, string>>({});
  const [created, setCreated] = useState<OpsOrgCreatedResponse | null>(null);

  const reset = () => {
    setOpen(false);
    setName("");
    setOwnerEmail("");
    setFieldErrors({});
    action.clearError();
    setCreated(null);
  };

  const onOpenChange = (next: boolean) => {
    if (next) {
      setOpen(true);
      return;
    }
    const hadCreated = created !== null;
    reset();
    if (hadCreated) {
      router.refresh();
    }
  };

  const onSubmit = async () => {
    const errors: Record<string, string> = {};
    if (!name.trim()) errors.name = "请输入 Organization 名称";
    if (!ownerEmail.trim()) errors.owner_email = "请输入首任 Owner 邮箱";
    else if (!/^[^\s@]+@[^\s@]+\.[^\s@]+$/.test(ownerEmail.trim())) {
      errors.owner_email = "请输入有效的邮箱地址";
    }
    setFieldErrors(errors);
    if (Object.keys(errors).length > 0) {
      action.reportError("请修正表单中标红的字段");
      return;
    }
    const outcome = await action.run(
      () =>
        action.request<OpsOrgCreatedResponse>("/orgs", {
          method: "POST",
          body: { name: name.trim(), owner_email: ownerEmail.trim() },
        }),
      { successMessage: "Organization 已开通", onSuccess: setCreated },
    );
    if (outcome.kind === "error" && outcome.error.param && (outcome.error.param === "name" || outcome.error.param === "owner_email")) {
      const { param, message } = outcome.error;
      setFieldErrors((prev) => ({ ...prev, [param as string]: message }));
    }
  };

  return (
    <>
      <Button onPress={() => onOpenChange(true)}>开通 Organization</Button>
      <Modal
        isOpen={open}
        onOpenChange={onOpenChange}
        title={created ? "Organization 已开通" : "开通 Organization"}
        description={
          created
            ? undefined
            : "开通后系统会创建 Organization 及首任 Owner 的邀请；邀请链接 7 天内有效、仅可使用一次。"
        }
        className="sm:max-w-[560px]"
        footer={
          created ? (
            <Button slot="close">完成</Button>
          ) : (
            <>
              <Button slot="close" variant="tertiary" isDisabled={submitting}>
                取消
              </Button>
              <Button isDisabled={submitting} onPress={() => void onSubmit()}>
                {submitting ? (
                  <>
                    <Spinner size="sm" label="提交中" />
                    开通中…
                  </>
                ) : (
                  "开通"
                )}
              </Button>
            </>
          )
        }
      >
        {created ? (
          <div className="flex flex-col gap-3">
            <div className="rounded-xl bg-default px-3 py-2 text-sm text-foreground">
              <span className="text-muted">Organization：</span>
              {created.org.name}
              <span className="text-muted"> · 首任 Owner 邀请已生成</span>
            </div>
            <OneTimeSecret
              title="邀请链接与一次性令牌仅显示这一次"
              linkLabel="邀请链接"
              link={created.invite_link}
              tokenLabel="一次性令牌"
              token={created.token}
              note="请立即复制并通过线下渠道发送给首任 Owner（对方在控制台 /invite/<token> 接受邀请并设置密码）。关闭此弹窗后将无法再次查看令牌。"
            />
          </div>
        ) : (
          <div className="flex flex-col gap-4">
            <FormField
              label="Organization 名称"
              name="name"
              placeholder="如 示例科技有限公司"
              value={name}
              onValueChange={setName}
              error={fieldErrors.name}
              isRequired
              isDisabled={submitting}
            />
            <FormField
              label="首任 Owner 邮箱"
              name="owner_email"
              type="email"
              placeholder="owner@example.com"
              description="系统会为该邮箱生成一条 Owner 角色的邀请（7 天有效）。"
              value={ownerEmail}
              onValueChange={setOwnerEmail}
              error={fieldErrors.owner_email}
              isRequired
              isDisabled={submitting}
            />
            {error ? <ErrorAlert message={error.message} requestId={error.requestId} /> : null}
          </div>
        )}
      </Modal>
    </>
  );
}
