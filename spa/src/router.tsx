import { createBrowserRouter } from 'react-router';

// One entry per page of web/app (ported task by task; see docs/plans/2026-12-18-web-spa-plan.md).
export const router = createBrowserRouter([
  { path: '*', element: <p>Learn App</p> },
]);
