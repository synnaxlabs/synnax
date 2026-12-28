// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package driver_test

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/driver"
	"github.com/synnaxlabs/x/io/fs"
	. "github.com/synnaxlabs/x/io/fs/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Releases on Windows", func() {
	It("Should wait for a program that holds a file for a moment", func() {
		const name = "synnax-driver-v0.63.1-windows.exe"
		dir := GinkgoT().TempDir()
		path := filepath.Join(dir, "0.63.1", name, name)
		Expect(os.MkdirAll(filepath.Dir(path), fs.UserRWX)).To(Succeed())
		Expect(os.WriteFile(path, []byte("binary"), fs.UserRW)).To(Succeed())
		r := MustOpen(driver.OpenReleases(driver.ReleasesConfig{
			Version: "0.63.1", Dirname: dir, DownloadDisabled: new(true),
		}))
		DropBackupPrivileges()
		release := HoldAlone(path)
		answer := make(chan *httptest.ResponseRecorder, 1)
		go func() {
			defer GinkgoRecover()
			res := httptest.NewRecorder()
			r.ServeHTTP(res, httptest.NewRequest(
				http.MethodGet, driver.ReleasesPath+name, nil,
			))
			answer <- res
		}()
		Consistently(answer).WithTimeout(100 * time.Millisecond).
			ShouldNot(Receive())
		release()
		var res *httptest.ResponseRecorder
		Eventually(answer).Should(Receive(&res))
		Expect(res.Code).To(Equal(http.StatusOK))
		Expect(res.Body.String()).To(Equal("binary"))
	})
})
