// Native in-app confirmation for private Link v2 URLs (/_ir/link?code=… -> /#/link?code=…).
// Hosted inside FileWindow size="fit" (centered floating modal on desktop, bottom sheet on phone)
// and fed prefetched LinkConfirmation data from App so it opens whole with zero loading flash.
import { useQueryClient } from "@tanstack/react-query";
import { CircleAlert } from "lucide-react";
import { useState } from "react";
import { api } from "./api/client";
import type { LinkConfirmation } from "./api/types.gen";
import { MainKey, SecondKey } from "./card";
import { useMe } from "./data";
import { faultOf } from "./faults";
import { t } from "./i18n";
import { linkAsks, MemberGrant, NodeChip, useOwnName, WhoChip } from "./linkgrant";
import { Field } from "./rows";
import { errText, nameError, toast } from "./toast";
import { Avatar, IrMark } from "./ui";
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
    const message = !code
      ? t("link.confirmMissing")
      : error === undefined || faultOf(error) === "no_such_request"
        ? t("link.confirmInvalid")
        : faultOf(error) === "no_permission"
          ? t("link.confirmAuth")
          : errText(error);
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
  const own = useOwnName();
  const mayGive = !!request.admin && !!request.back;
  const [member, setMember] = useState(false);
  const [busy, setBusy] = useState<"accept" | "deny" | null>(null);
  const [errMsg, setErrMsg] = useState("");

  const submit = async (accept: boolean) => {
    if (busy) return;
    setBusy(accept ? "accept" : "deny");
    setErrMsg("");
    try {
      await api.confirmLink(accept ? { code, ...(mayGive && member ? { member } : {}) } : { code, deny: true });
      void qc.invalidateQueries({ queryKey: ["apps"] });
      void qc.invalidateQueries({ queryKey: ["confirms"] });
      toast(t(!accept ? "toast.denied" : request.back && !request.admin ? "link.confirmDonePendingBack" : "link.confirmDone"));
      onClose();
    } catch (e) {
      setErrMsg(faultOf(e) === "no_such_request" ? t("link.confirmInvalid") : nameError(e) || errText(e));
      setBusy(null);
    }
  };

  const senderName = request.by.name || request.by.id;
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
          <h2 className="m-0 truncate text-base font-semibold leading-5 text-ink">{t("link.confirmTitle")}</h2>
          <p className="m-0 mt-0.5 truncate text-xs text-ink-3">{linkAsks(request.back, request.name, own)}</p>
        </div>
      </div>

      <div className="no-bar min-h-0 flex-1 overflow-y-auto">
        <div className="flex flex-col px-2.5 py-1.5 shadow-[inset_0_1px_0_var(--edge)]">
          <Field label={t("link.confirmFrom")}>
            <NodeChip name={request.name} />
            <WhoChip id={request.by.id} name={senderName} />
          </Field>
          <Field label={t("link.confirmAs")}>
            <WhoChip id={me?.id} name={request.login} avatar={me?.avatar} />
          </Field>
        </div>

        {mayGive ? (
          <div className="px-2.5 py-2 shadow-[inset_0_1px_0_var(--edge)]">
            <MemberGrant who={{ id: request.by.id, name: senderName }} on={member} onChange={setMember} />
          </div>
        ) : (
          request.back && (
            <p role="status" className="m-0 px-5 py-2.5 text-xs leading-5 text-ink-3 shadow-[inset_0_1px_0_var(--edge)]">
              {t("link.needsAdmin", { name: own })}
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
        <SecondKey disabled={!!busy} onClick={() => void submit(false)}>
          {t("ask.deny")}
        </SecondKey>
        <MainKey busy={busy === "accept"} disabled={!!busy} onClick={() => void submit(true)}>
          {t("link.accept")}
        </MainKey>
      </div>
    </div>
  );
}
