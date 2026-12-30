// [INPUT]: 依赖 react、react-dom/client、./App、./components/ErrorBoundary 与 ./index.css
// [OUTPUT]: 挂载 React 19 StrictMode 与顶层 ErrorBoundary 根实例至 DOM #root 节点
// [POS]: web/src 的前端打包与浏览器运行期唯一引导入口
// [PROTOCOL]: 变更时更新此头部，然后检查 AGENTS.md
import React from "react";
import ReactDOM from "react-dom/client";

import { App } from "./App";
import { ErrorBoundary } from "./components/ErrorBoundary";
import "./index.css";

ReactDOM.createRoot(document.getElementById("root")!).render(
  <React.StrictMode>
    <ErrorBoundary>
      <App />
    </ErrorBoundary>
  </React.StrictMode>,
);
