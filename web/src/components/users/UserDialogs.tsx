"use client";

import { useState, type FormEvent } from "react";
import { ModalViewport } from "@/components/liquid-glass/ModalViewport";

export interface User {
  id: string;
  username: string;
  display: string;
  email: string;
  role: "admin";
  enabled: boolean;
  lastLogin: string;
}

export const ROLE_LABEL: Record<User["role"], string> = {
  admin: "管理员",
};

const inputCls =
  "h-9 w-full rounded-md border border-input bg-background px-3 text-sm text-foreground outline-none focus:ring-2 focus:ring-primary/40";
const labelCls = "text-xs font-medium text-muted-foreground";

export function EditUserDialog({
  user,
  onClose,
  onSubmit,
}: {
  user: User | null;
  onClose: () => void;
  onSubmit: (data: { display: string; email: string; role: User["role"] }) => Promise<void> | void;
}) {
  const [display, setDisplay] = useState(user?.display || "");
  const [email, setEmail] = useState(user?.email || "");
  const [submitting, setSubmitting] = useState(false);

  if (!user) return null;

  const submit = async (event: FormEvent) => {
    event.preventDefault();
    setSubmitting(true);
    try {
      await onSubmit({ display: display.trim() || user.username, email: email.trim(), role: "admin" });
      onClose();
    } finally {
      setSubmitting(false);
    }
  };

  return (
    <ModalViewport onClose={onClose} className="w-full max-w-md rounded-2xl border bg-card p-5 shadow-xl">
      <h3 id="edit-user-title" className="text-base font-semibold">编辑管理员资料</h3>
      <form onSubmit={submit} className="mt-4 space-y-3">
        <div>
          <label className={labelCls}>用户名</label>
          <input value={user.username} disabled className={inputCls + " opacity-60"} />
        </div>
        <div>
          <label className={labelCls}>显示名称</label>
          <input value={display} onChange={(e) => setDisplay(e.target.value)} className={inputCls} />
        </div>
        <div>
          <label className={labelCls}>邮箱</label>
          <input type="email" value={email} onChange={(e) => setEmail(e.target.value)} className={inputCls} />
        </div>
        <div className="flex justify-end gap-2 pt-2">
          <button type="button" onClick={onClose} className="h-9 rounded-md border px-3 text-sm hover:bg-accent">取消</button>
          <button type="submit" disabled={submitting} className="h-9 rounded-md bg-primary px-4 text-sm font-medium text-primary-foreground hover:bg-primary/90 disabled:opacity-50">
            {submitting ? "保存中..." : "保存"}
          </button>
        </div>
      </form>
    </ModalViewport>
  );
}

export function ResetPasswordDialog({
  user,
  onClose,
  onSubmit,
}: {
  user: User | null;
  onClose: () => void;
  onSubmit: (password: string) => Promise<void> | void;
}) {
  const [password, setPassword] = useState("");
  const [submitting, setSubmitting] = useState(false);

  if (!user) return null;

  const submit = async (event: FormEvent) => {
    event.preventDefault();
    if (password.length < 8) return;
    setSubmitting(true);
    try {
      await onSubmit(password);
      onClose();
    } finally {
      setSubmitting(false);
    }
  };

  return (
    <ModalViewport onClose={onClose} className="w-full max-w-md rounded-2xl border bg-card p-5 shadow-xl">
      <h3 id="reset-pw-title" className="text-base font-semibold">重置管理员密码</h3>
      <form onSubmit={submit} className="mt-4 space-y-3">
        <div>
          <label className={labelCls}>新密码（至少 8 位）</label>
          <input type="password" minLength={8} required value={password} onChange={(e) => setPassword(e.target.value)} className={inputCls} />
        </div>
        <div className="flex justify-end gap-2 pt-2">
          <button type="button" onClick={onClose} className="h-9 rounded-md border px-3 text-sm hover:bg-accent">取消</button>
          <button type="submit" disabled={submitting || password.length < 8} className="h-9 rounded-md bg-primary px-4 text-sm font-medium text-primary-foreground hover:bg-primary/90 disabled:opacity-50">
            {submitting ? "重置中..." : "确认重置"}
          </button>
        </div>
      </form>
    </ModalViewport>
  );
}
