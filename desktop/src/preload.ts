// The renderer's only door to native features (web/src/app/desktop.ts describes it). Sandboxed:
// no Node, just these calls.
import { contextBridge, ipcRenderer, webUtils } from "electron";

contextBridge.exposeInMainWorld("pengupool", {
  platform: process.platform,
  arch: process.arch,
  environment: ipcRenderer.sendSync("env:current") as { id: string; name: string } | null,
  connection: () => ipcRenderer.invoke("host:connection"),
  restartHost: () => ipcRenderer.invoke("host:restart"),
  shutdown: () => ipcRenderer.invoke("host:shutdown"),
  environments: () => ipcRenderer.invoke("env:list"),
  switchEnvironment: (id: string | null, name?: string) => ipcRenderer.invoke("env:switch", id, name),
  pickFolder: (defaultPath?: string) => ipcRenderer.invoke("dialog:pickFolder", defaultPath),
  pathForFile: (file: File) => webUtils.getPathForFile(file),
  openExternal: (url: string) => ipcRenderer.send("shell:openExternal", url),
  copySignIn: (what: "token" | "link") => ipcRenderer.invoke("clipboard:copySignIn", what),
  revealPath: (path: string) => ipcRenderer.send("shell:reveal", path),
  notify: (title: string, body: string, key?: string) => ipcRenderer.send("app:notify", title, body, key ?? ""),
  unnotify: (keys: string[]) => ipcRenderer.send("app:unnotify", keys),
  setBadge: (count: number) => ipcRenderer.send("app:badge", count),
  installUpdate: (path: string) => ipcRenderer.invoke("update:install", path),
});
