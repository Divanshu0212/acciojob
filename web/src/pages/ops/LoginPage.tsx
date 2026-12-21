import { useState, type FormEvent } from "react";
import { Navigate, useNavigate, useSearchParams } from "react-router";
import { MOCK } from "@/api/client";
import { useLogin, useMe } from "@/api/hooks";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { Input, Label } from "@/components/ui/input";

export default function LoginPage() {
  const [sp] = useSearchParams();
  const next = sp.get("next") || "/ops";
  const nav = useNavigate();
  const me = useMe();
  const login = useLogin();
  const [username, setUsername] = useState("");
  const [password, setPassword] = useState("");

  if (me.data) return <Navigate to={next} replace />;

  const submit = (e: FormEvent) => {
    e.preventDefault();
    login.mutate({ username: username.trim(), password }, { onSuccess: () => nav(next, { replace: true }) });
  };

  return (
    <div className="grid min-h-full place-items-center p-4">
      <Card className="w-full max-w-sm">
        <CardHeader>
          <div className="mb-2 grid size-10 place-items-center rounded-lg bg-primary text-lg font-bold text-primary-foreground" aria-hidden>
            D
          </div>
          <CardTitle className="text-lg">Dellivery ops console</CardTitle>
          <CardDescription>Sign in to the NDR rescue desk.</CardDescription>
        </CardHeader>
        <CardContent>
          <form onSubmit={submit} className="flex flex-col gap-3">
            <div className="flex flex-col gap-1">
              <Label htmlFor="username">Username</Label>
              <Input id="username" autoComplete="username" value={username} onChange={(e) => setUsername(e.target.value)} required autoFocus />
            </div>
            <div className="flex flex-col gap-1">
              <Label htmlFor="password">Password</Label>
              <Input id="password" type="password" autoComplete="current-password" value={password} onChange={(e) => setPassword(e.target.value)} required />
            </div>
            {login.isError ? (
              <p role="alert" className="text-sm text-red-600 dark:text-red-400">
                {login.error.status === 401 ? "Wrong username or password." : login.error.message}
              </p>
            ) : null}
            <Button type="submit" disabled={login.isPending}>
              {login.isPending ? "Signing in…" : "Sign in"}
            </Button>
            {MOCK ? (
              <p className="text-xs text-muted-foreground">
                Mock mode: <code>ritu / pass</code> (lead) or <code>fatima / pass</code> (ops).
              </p>
            ) : null}
          </form>
        </CardContent>
      </Card>
    </div>
  );
}
