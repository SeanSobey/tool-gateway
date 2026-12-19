// pnpm hook (read by pnpm install). Gives openapi-typescript, and only it, TypeScript 5.
//
// openapi-typescript 7 declares `typescript ^5.x` as a peer dependency and needs
// TypeScript 5's compiler API (`ts.factory`). The UI itself uses TypeScript 7, whose
// package has no compiler API. pnpm resolves a peer from the project, and neither
// `pnpm.overrides` nor `pnpm.packageExtensions` changes that (both tried with pnpm 10.12),
// so this turns the peer into openapi-typescript's own dependency. TypeScript 5 is then
// installed under openapi-typescript only; the UI's `typescript` stays 7. This was approved. See README.md, "Types from the contract".
module.exports = {
  hooks: {
    readPackage(pkg) {
      if (pkg.name === 'openapi-typescript') {
        if (pkg.peerDependencies) delete pkg.peerDependencies.typescript;
        if (pkg.peerDependenciesMeta) delete pkg.peerDependenciesMeta.typescript;
        pkg.dependencies = { ...pkg.dependencies, typescript: '^5.9.3' };
      }
      return pkg;
    },
  },
};
