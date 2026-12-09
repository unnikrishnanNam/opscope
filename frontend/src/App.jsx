import { lazy, Suspense } from "react";
import { Navigate, Route, Routes } from "react-router";
import Layout from "./components/Layout.jsx";
import Home from "./pages/Home.jsx";
import ManageClusters from "./pages/ManageClusters.jsx";
import AddCluster from "./pages/AddCluster.jsx";
import ResourceList from "./pages/ResourceList.jsx";
import Overview from "./pages/Overview.jsx";
import Issues from "./pages/Issues.jsx";
import Changes from "./pages/Changes.jsx";
import ResourceDetail from "./pages/ResourceDetail.jsx";
import NotFound from "./pages/NotFound.jsx";
import { Skeleton } from "./components/Loading.jsx";
import { allPages } from "./sections.js";

// The Topology page, with its map, layout and time machine, is the largest
// page by far, so it's loaded when it's first opened rather than with the
// rest (the build warned at 500 kB).
const Topology = lazy(() => import("./pages/Topology.jsx"));

// The component kit (/kit) exists only in development. In a production build
// import.meta.env.DEV is false, so this whole branch and the kit's code are
// left out of the bundle.
const Kit = import.meta.env.DEV ? lazy(() => import("./kit/Kit.jsx")) : null;

// All routes. Every page renders inside <Layout> (sidebar + top bar).
//
//   /                         opens the first cluster, or welcomes you when there are none
//   /clusters                 list and remove clusters
//   /clusters/add             add a cluster
//   /c/:clusterId/<page>      a page for one cluster, e.g. /c/lab/workloads/pods
//   /c/:clusterId/<page>/:namespace/:name   one object, e.g. /c/lab/workloads/pods/web/api-1
//   /c/:clusterId/<page>/:name              one cluster-wide object, e.g. /c/lab/nodes/worker-1
//   ...?ns=default            the selected namespace (none = all namespaces)
//   /kit                      component kit, development only (outside the layout)
export default function App() {
  return (
    <Routes>
      {Kit && (
        <Route
          path="kit"
          element={
            <Suspense>
              <Kit />
            </Suspense>
          }
        />
      )}
      <Route element={<Layout />}>
        <Route index element={<Home />} />
        <Route path="clusters" element={<ManageClusters />} />
        <Route path="clusters/add" element={<AddCluster />} />
        <Route path="c/:clusterId">
          <Route index element={<Navigate to="overview" replace />} />
          {allPages
            .filter((page) => !page.noList)
            .map((page) => (
              <Route key={page.path} path={page.path} element={pageElement(page)} />
            ))}
          {allPages
            .filter((page) => page.resource)
            .map((page) => (
              <Route
                key={`${page.path}/detail`}
                path={page.clusterScoped ? `${page.path}/:name` : `${page.path}/:namespace/:name`}
                element={<ResourceDetail page={page} />}
              />
            ))}
        </Route>
        <Route path="*" element={<NotFound />} />
      </Route>
    </Routes>
  );
}

// The overview, the topology, the issues and the changes have their own pages; every
// other page is a table of one resource type.
function pageElement(page) {
  if (page.path === "overview") return <Overview page={page} />;
  if (page.path === "topology")
    return (
      <Suspense fallback={<Skeleton height={480} />}>
        <Topology page={page} />
      </Suspense>
    );
  if (page.path === "issues") return <Issues page={page} />;
  if (page.path === "changes") return <Changes page={page} />;
  return <ResourceList page={page} />;
}
