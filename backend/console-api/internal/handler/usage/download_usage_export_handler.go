// Code scaffolded by goctl. Safe to edit.
// goctl 1.11.0

package usage

import (
	"io"
	"net/http"
	"os"
	"strconv"

	"github.com/poorCode/sass-platform/backend/console-api/internal/logic/usage"
	"github.com/poorCode/sass-platform/backend/console-api/internal/svc"
	"github.com/poorCode/sass-platform/backend/console-api/internal/types"
	"github.com/poorCode/sass-platform/backend/internal/apperror"
	"github.com/zeromicro/go-zero/rest/httpx"
)

// DownloadUsageExport streams the completed CSV export file as text/csv.
func DownloadUsageExportHandler(svcCtx *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req types.ExportIDReq
		if err := httpx.Parse(r, &req); err != nil {
			apperror.Write(w, r, apperror.ParseError(err))
			return
		}

		l := usage.NewDownloadUsageExportLogic(r.Context(), svcCtx)
		file, err := l.DownloadUsageExport(&req)
		if err != nil {
			apperror.Write(w, r, err)
			return
		}
		w.Header().Set("Content-Type", "text/csv; charset=utf-8")
		w.Header().Set("Content-Disposition", `attachment; filename="`+file.Filename+`"`)
		if file.Data != nil {
			w.Header().Set("Content-Length", strconv.Itoa(len(file.Data)))
			_, _ = w.Write(file.Data)
			return
		}
		// Legacy row (file_path before migration 000008): read the local file.
		f, err := os.Open(file.Path)
		if err != nil {
			apperror.Write(w, r, apperror.NotFound())
			return
		}
		defer f.Close()
		_, _ = io.Copy(w, f)
	}
}
