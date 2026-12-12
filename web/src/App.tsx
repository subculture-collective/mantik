import { useState } from "react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { RouterProvider } from "@tanstack/react-router";
import { makeRouter, type AppRouter } from "./router";

/** App is the whole web app. Tests pass their own router and query client. */
export function App({ router, queryClient }: { router?: AppRouter; queryClient?: QueryClient }) {
  const [client] = useState(() => queryClient ?? new QueryClient());
  const [r] = useState(() => router ?? makeRouter());
  return (
    <QueryClientProvider client={client}>
      <RouterProvider router={r} />
    </QueryClientProvider>
  );
}
