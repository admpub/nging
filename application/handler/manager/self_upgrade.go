package manager

import (
	"context"
	"fmt"
	"mime/multipart"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/admpub/once"
	"github.com/coscms/webcore/cmd"
	"github.com/coscms/webcore/cmd/bootconfig"
	"github.com/coscms/webcore/library/backend"
	"github.com/coscms/webcore/library/common"
	"github.com/coscms/webcore/library/config"
	"github.com/coscms/webcore/library/license"
	"github.com/coscms/webcore/library/notice"
	"github.com/webx-top/com"
	"github.com/webx-top/echo"
	"github.com/webx-top/echo/code"
	"github.com/webx-top/echo/param"
)

func selfExit() {
	cmd.SelfRestart()
}

var _inDocker bool
var _inDockerOnce once.Once

func inDocker() bool {
	if com.IsWindows {
		return false
	}
	_inDockerOnce.Do(initInDockerDetect)
	return _inDocker
}

func initInDockerDetect() {
	_inDocker = common.InDocker()
}

func dockerPullMessage(ctx echo.Context) string {
	image := bootconfig.ContainerImage
	if len(image) > 0 {
		image += `:latest`
	}
	return ctx.T(`当前程序在 Docker 内运行。请执行命令 "docker pull %s" 来升级`, image)
}

func selfUpgrade(ctx echo.Context) error {
	if config.FromFile().Settings().Debug && ctx.Formx(`restart`).Bool() { // url: /manager/upgrade?restart=true
		selfExit()
		return nil
	}
	if ctx.Formx(`upload`).Bool() {
		if inDocker() {
			return ctx.NewError(code.Unsupported, dockerPullMessage(ctx))
		}
		if ctx.IsPost() {
			return selfUpgradeUpload(ctx)
		}
		ctx.Set(`os`, config.Version.BuildOS)
		ctx.Set(`arch`, config.Version.BuildArch)
		ctx.Set(`version`, license.Version())
		ctx.Set(`package`, license.Package())
		return ctx.Render(`manager/upgrade`, nil)
	}
	data := ctx.Data()
	if ctx.Formx(`local`).Bool() { // url: /manager/upgrade?local=true
		return ctx.JSON(data.SetData(echo.H{
			`local`: config.Version,
		}))
	}
	download := ctx.Formx(`download`).Bool()
	exit := ctx.Formx(`exit`).Bool()
	if (download || exit) && inDocker() {
		return ctx.JSON(data.SetInfo(dockerPullMessage(ctx), code.Unsupported.Int()))
	}
	if !download && exit { // url: /manager/upgrade?exit=true
		nonce := ctx.Formx(`nonce`).String()
		expected, ok := ctx.Session().Get(`nging.exit.nonce`).(string)
		if !ok {
			return ctx.JSON(data.SetError(ctx.NewError(code.InvalidParameter, `无效参数: %s`, `nonce`).SetZone(`nonce`)))
		}
		if nonce != expected {
			return ctx.JSON(data.SetError(ctx.NewError(code.InvalidParameter, `无效参数: %s`, `nonce`).SetZone(`nonce`)))
		}
		ctx.Session().Delete(`nging.exit.nonce`).Save()
		selfExit()
		return ctx.JSON(data.SetInfo(ctx.T(`升级成功`), code.Success.Int()))
	}
	version := ctx.Formx(`version`).String()
	info, err := license.LatestVersion(ctx, version, download)
	if err != nil {
		return ctx.JSON(data.SetError(err))
	}
	if download { // url: /manager/upgrade?download=true
		nonce := ctx.Formx(`nonce`).String()
		expected, ok := ctx.Session().Get(`nging.upgrade.nonce`).(string)
		if !ok {
			return ctx.JSON(data.SetError(ctx.NewError(code.InvalidParameter, `无效参数: %s`, `nonce`).SetZone(`nonce`)))
		}
		if nonce != expected {
			return ctx.JSON(data.SetError(ctx.NewError(code.InvalidParameter, `无效参数: %s`, `nonce`).SetZone(`nonce`)))
		}
		ctx.Session().Delete(`nging.upgrade.nonce`)
		err = info.Upgrade(ctx, echo.Wd(), `none`)
		if err != nil {
			return ctx.JSON(data.SetError(err))
		}
		if !exit {
			nonce = param.AsString(time.Now().UnixMilli())
			ctx.Session().Set(`nging.exit.nonce`, nonce)
			data.SetData(echo.H{`nonce`: nonce})
		} else {
			ctx.Session().Save()
			selfExit()
		}
		return ctx.JSON(data.SetInfo(ctx.T(`升级成功`), code.Success.Int()))
	}
	nonce := time.Now().UnixMilli()
	ctx.Session().Set(`nging.upgrade.nonce`, param.AsString(nonce))
	return ctx.JSON(data.SetData(echo.H{
		`local`:  config.Version,
		`remote`: info,
		`isNew`:  info.IsNew(),
		`nonce`:  nonce,
	}))
}

func selfUpgradeUpload(ctx echo.Context) error {
	var username string
	user := backend.User(ctx)
	if user != nil {
		username = user.Username
	}
	pv := &license.ProductVersion{}
	np := notice.NewP(ctx, `ngingUploadNewVersion`, username, context.Background()).AutoComplete(true)
	pv.SetProgressor(np)
	saveTo := filepath.Join(echo.Wd(), `data/cache/nging-new-version`, `upload`)
	err := com.MkdirAll(saveTo, os.ModePerm)
	if err != nil {
		return err
	}
	var newFileName string
	_, err = ctx.SaveUploadedFile(`file`, saveTo, func(fh *multipart.FileHeader) (string, error) {
		newFileName = filepath.Base(fh.Filename)
		extension := strings.ToLower(filepath.Ext(fh.Filename))
		if extension != `.gz` && extension != `.tar` && extension != `.tar.gz` && extension != `.zip` {
			return newFileName, fmt.Errorf(`sorry, uploading this file is not supported. only files with the extension “%s” or “%s” can be uploaded`, `.tar.gz`, `.zip`)
		}
		return newFileName, nil
	})
	if err != nil {
		return err
	}
	saveTo += echo.FilePathSeparator + newFileName
	pv.SetDownloadedPath(saveTo)
	err = pv.Extract()
	if err != nil {
		return err
	}
	err = pv.Upgrade(ctx, echo.Wd(), `none`)
	if err != nil {
		return err
	}
	go func() {
		time.Sleep(time.Millisecond * 500)
		selfExit()
	}()
	data := ctx.Data()
	data.SetData(echo.H{`newVersion`: pv.Version})
	data.SetInfo(ctx.T(`软件更新成功。正在重启中，请稍候...`), code.Success.Int())
	return ctx.JSON(data)
}
