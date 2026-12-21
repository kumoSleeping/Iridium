// Native in-app confirmation for private Link v2 URLs (/_ir/link?code=… -> /#/link?code=…).
// Hosted inside FileWindow size="fit" (centered floating modal on desktop, bottom sheet on phone)
// and fed prefetched LinkConfirmation data from App so it opens whole with zero loading flash.
import { useQueryClient } from "@tanstack/react-query";
import { CircleAlert } from "lucide-react";
import { useState } from "react";
import { api, ApiError } from "./api/client";
import type { LinkConfirmation, LinkScope } from "./api/types.gen";
import { MainKey, SecondKey } from "./card";
import { useMe } from "./data";
import { t } from "./i18n";
import { Field } from "./rows";
import { nameError, toast } from "./toast";
import { Avatar, IrMark, Switch } from "./ui";
import { personPattern } from "./who";

export function LinkConfirmDialog({
  code,
  request,
  error,
  onClose,
}: {
  code: string;
  request?: LinkConfirmation;
  error?: unknown;
  onClose: () => void;
}) {
  if (!code || error || !request) {
    const status = error instanceof ApiError ? error.status : 0;
    const message = !code
      ? t("link.confirmMissing")
      : status === 403
        ? t("link.confirmAuth")
        : t("link.confirmInvalid");
    return (
      <div className="flex min-h-0 flex-1 flex-col">
        <div className="flex items-center gap-3 px-5 pt-5 pb-4 pr-12">
          <span className="grid size-10 shrink-0 place-items-center rounded-full g-disc text-err">
            <CircleAlert size={20} aria-hidden />
          </span>
          <div className="min-w-0">
            <h2 className="m-0 truncate text-base font-semibold leading-5 text-ink">{t("link.confirmTitle")}</h2>
            <p role="status" className="m-0 mt-1 text-sm text-ink-3">{message}</p>
          </div>
        </div>
        <div className="flex shrink-0 items-center justify-end px-5 py-3.5 shadow-[inset_0_1px_0_var(--edge)]">
          <SecondKey onClick={onClose}>{t("nav.close")}</SecondKey>
        </div>
      </div>
    );
  }
  return <LinkConfirmBody key={code} code={code} request={request} onClose={onClose} />;
}

function LinkConfirmBody({ code, request, onClose }: { code: string; request: LinkConfirmation; onClose: () => void }) {
  const qc = useQueryClient();
  const me = useMe().data;
  const canShareBack = !!request.admin && !!request.back;
  const [shareBack, setShareBack] = useState(canShareBack);
  const [busy, setBusy] = useState(false);
  const [errMsg, setErrMsg] = useState("");

  const submit = async () => {
    if (busy) return;
    setBusy(true);
    setErrMsg("");
    const payload: { code: string; back?: LinkScope | null } = {
      code,
      ...(canShareBack ? { back: shareBack ? {} : null } : {}),
    };
    try {
      await api.confirmLink(payload);
      void qc.invalidateQueries({ queryKey: ["apps"] });
      void qc.invalidateQueries({ queryKey: ["confirms"] });
      toast(request.back && !canShareBack ? t("link.confirmDonePendingBack") : t("link.confirmDone"));
      onClose();
    } catch (e) {
      const status = e instanceof ApiError ? e.status : 0;
      setErrMsg(status === 422 ? t("link.confirmInvalid") : nameError(e) || t("link.confirmFailed"));
      setBusy(false);
    }
  };

  const senderName = request.by.name || request.by.id;
  const senderID = request.by.name && request.by.id !== request.by.name ? request.by.id : "";

  return (
    <div className="flex min-h-0 flex-1 flex-col">
      <div className="flex shrink-0 items-center gap-3 px-5 pt-5 pb-4 pr-12">
        <span className="relative grid shrink-0">
          <Avatar name={request.name} size={40} pattern={personPattern(request.by.id)} />
          <span className="absolute -right-0.5 -bottom-0.5 grid size-4.5 place-items-center rounded-full bg-paper text-ink-2 shadow-(--shadow-soft)">
            <IrMark size={10} />
          </span>
        </span>
        <div className="min-w-0 flex-1">
          <div className="flex items-center gap-2">
            <h2 className="m-0 truncate text-base font-semibold leading-5 text-ink">{t("link.confirmTitle")}</h2>
            <span className="g-tag shrink-0 rounded-sm px-1.5 text-[11px] leading-4.5 font-medium text-ink-2">
              {t(request.back ? "link.twoWay" : "link.oneWay")}
            </span>
          </div>
          <p className="m-0 mt-0.5 truncate text-xs text-ink-3">{request.name}</p>
        </div>
      </div>

      <div className="no-bar min-h-0 flex-1 overflow-y-auto">
        <div className="flex flex-col px-2.5 py-1.5 shadow-[inset_0_1px_0_var(--edge)]">
          <Field label={t("link.confirmFrom")}>
            <span className="truncate text-sm text-ink">{senderName}</span>
            {senderID && <span className="min-w-0 truncate font-mono text-[11.5px] text-ink-4">{senderID}</span>}
          </Field>
          <Field label={t("link.confirmAs")}>
            <Avatar src={me?.avatar} name={request.login} size={18} pattern={personPattern(me?.id)} />
            <span className="truncate text-sm text-ink">{request.login}</span>
          </Field>
        </div>

        {canShareBack ? (
          <div className="flex flex-col px-2.5 py-2 shadow-[inset_0_1px_0_var(--edge)]">
            <div className="flex min-h-9 items-center justify-between gap-3 px-2.5">
              <div className="min-w-0">
                <div className="truncate text-sm font-medium text-ink">{t("link.shareBackTo", { name: request.name })}</div>
                <div className="text-xs text-ink-3">{shareBack ? t("link.shareBackOn", { name: request.name }) : t("link.shareBackOff")}</div>
              </div>
              <Switch label={t("link.shareBackTo", { name: request.name })} on={shareBack} onChange={setShareBack} />
            </div>
          </div>
        ) : (
          request.back && (
            <p role="status" className="m-0 px-5 py-2.5 text-xs leading-5 text-ink-3 shadow-[inset_0_1px_0_var(--edge)]">
              {t("link.confirmPendingBack")}
            </p>
          )
        )}

        {errMsg && (
          <p role="alert" className="m-0 px-5 pb-2.5 text-xs text-err">
            {errMsg}
          </p>
        )}
      </div>

      <div className="flex shrink-0 items-center justify-end gap-2 px-5 py-3.5 shadow-[inset_0_1px_0_var(--edge)]">
        <SecondKey disabled={busy} onClick={onClose}>
          {t("me.cancel")}
        </SecondKey>
        <MainKey busy={busy} disabled={busy} onClick={() => void submit()}>
          {t("link.confirmAction")}
        </MainKey>
      </div>
    </div>
  );
}
